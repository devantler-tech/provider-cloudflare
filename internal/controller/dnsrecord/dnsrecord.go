// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package dnsrecord reconciles DNSRecord managed resources with the DNS
// records of Cloudflare zones.
package dnsrecord

import (
	"context"
	"slices"
	"strings"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	"k8s.io/utils/ptr"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

const (
	errZone    = "cannot find the zone"
	errGet     = "cannot get the DNS record that the crossplane.io/external-name annotation names"
	errFind    = "cannot look the DNS record up by its name and type"
	errNotThis = "the crossplane.io/external-name annotation names the %s record %q, not this DNSRecord's %s record %q; set it to the ID of this record, or remove it to look the record up by name and type"
	errCreate  = "cannot create the DNS record"
	errUpdate  = "cannot update the DNS record"
	errDelete  = "cannot delete the DNS record"
	errGone    = "the DNS record does not exist"
)

// The names of the fields that drift reports.
const (
	fieldContent      = "content"
	fieldTTL          = "ttl"
	fieldProxied      = "proxied"
	fieldPriority     = "priority"
	fieldComment      = "comment"
	fieldFlattenCNAME = "flattenCname"
)

// proxiable are the record types that can be proxied.
var proxiable = []string{"A", "AAAA", "CNAME"}

// SetupGated adds a controller that reconciles DNSRecords once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.DNSRecordGroupKind,
		GVK:       v1alpha1.DNSRecordGroupVersionKind,
		Object:    &v1alpha1.DNSRecord{},
		List:      &v1alpha1.DNSRecordList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.DNSRecord](&reconciler.Connector[*v1alpha1.DNSRecord]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
				Deletes:  true,
			}),
		},
	})
}

// NewExternal returns the external client of DNSRecords.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.DNSRecord] {
	return &external{client: c}
}

// external is connected once per reconcile. It keeps the zone ID, which must
// never reach the managed resource, the record Observe found, and the spec
// as it was before Observe late-initialized it.
type external struct {
	client  *cloudflare.Client
	zoneID  string
	record  *cloudflare.DNSRecord
	managed *v1alpha1.DNSRecordParameters
}

// Observe reads the record that the external name, its ID, names, or
// without one looks the record up by its name and type, and adopts it when
// the zone has exactly one, or exactly one of them has the spec's content and
// its ID will be saved: it records its ID as the external name. When the record
// the external name names is gone, it adopts the zone's one record of the
// spec's name, type and content instead (see find).
func (e *external) Observe(ctx context.Context, cr *v1alpha1.DNSRecord) (managed.ExternalObservation, error) {
	p := &cr.Spec.ForProvider
	zoneID, err := e.client.ZoneID(ctx, p.ZoneName)
	if cloudflare.IsZoneNotFound(err) && meta.WasDeleted(cr) {
		// The zone is gone, and every record of it.
		return managed.ExternalObservation{}, nil
	}
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrap(err, errZone)
	}
	e.zoneID = zoneID
	r, err := e.find(ctx, cr)
	if err != nil || r == nil {
		return managed.ExternalObservation{}, err
	}
	e.record = r
	adopted := meta.GetExternalName(cr) != r.ID
	if adopted {
		meta.SetExternalName(cr, r.ID)
	}
	cr.Status.AtProvider = observation(r)
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{ResourceExists: true}, nil
	}
	e.managed = p.DeepCopy()
	cr.SetConditions(xpv2.Available())
	drifted := drift(*p, r)
	return managed.ExternalObservation{
		ResourceExists:   true,
		ResourceUpToDate: len(drifted) == 0,
		Diff:             strings.Join(drifted, ", "),
		// The update that saves the late-initialized spec also saves the
		// adopted record's ID. Without LateInitialize, the update that
		// adds the finalizer saves it on the first reconcile; otherwise
		// the record is looked up by name and type again.
		ResourceLateInitialized: reconciler.LateInitializes(cr) && (lateInitialize(p, r) || adopted),
	}, nil
}

// savesExternalName reports whether this reconcile saves an ID that Observe
// adopts: the late-initialize update saves it, or without LateInitialize the
// update that adds the finalizer. A record of a set is adopted by its content
// only then. Its ID must be saved, or a later content change would pick
// another record of the set. A DNSRecord being deleted never adopts one: the
// retry after its delete would find the set's last record alone and take it.
func savesExternalName(cr *v1alpha1.DNSRecord) bool {
	if meta.WasDeleted(cr) {
		return false
	}
	return reconciler.LateInitializes(cr) || !meta.FinalizerExists(cr, managed.FinalizerName)
}

// find returns the record that the external name names, or without one the
// zone's one record of the spec's name and type, or nil when there is none.
// When several records have the spec's name and type, it is the one of them
// with the spec's content, if this reconcile saves its ID (savesExternalName).
// A record the external name names must have the spec's name and type. When
// that record is gone, the zone's one record of the spec's name, type and
// content is returned instead: a create whose response was lost made it, and
// it must be adopted rather than made again. A record with other content may
// belong to another DNSRecord of the same set, so it is never taken. A
// DNSRecord being deleted never takes another record this way.
func (e *external) find(ctx context.Context, cr *v1alpha1.DNSRecord) (*cloudflare.DNSRecord, error) {
	p := cr.Spec.ForProvider
	id := meta.GetExternalName(cr)
	if id == "" {
		return e.findWithoutID(ctx, cr)
	}
	r, err := e.client.GetDNSRecord(ctx, e.zoneID, id)
	if cloudflare.IsNotFound(err) {
		if meta.WasDeleted(cr) {
			// The record it managed is gone. A record with the same
			// content may be another DNSRecord's, and taking it here would
			// delete it.
			return nil, nil
		}
		r, err := e.client.FindDNSRecord(ctx, e.zoneID, p.Name, p.Type, &p.Content)
		return r, errors.Wrap(err, errFind)
	}
	if err != nil {
		return nil, errors.Wrap(err, errGet)
	}
	if !strings.EqualFold(r.Name, p.Name) || r.Type != p.Type {
		return nil, errors.Errorf(errNotThis, r.Type, r.Name, p.Type, p.Name)
	}
	return r, nil
}

// findWithoutID returns the zone's one record of the spec's name and type, or
// nil when there is none. When there are several, it is the one of them with
// the spec's content, if this reconcile saves its ID (savesExternalName).
func (e *external) findWithoutID(ctx context.Context, cr *v1alpha1.DNSRecord) (*cloudflare.DNSRecord, error) {
	p := cr.Spec.ForProvider
	r, err := e.client.FindDNSRecord(ctx, e.zoneID, p.Name, p.Type, nil)
	var several *cloudflare.AmbiguousDNSRecordError
	if errors.As(err, &several) && savesExternalName(cr) {
		// A record set: its one record with the spec's content is this
		// DNSRecord's. With none, the record may have drifted, and making
		// another would duplicate it, so the ambiguity stands.
		match, matchErr := e.client.FindDNSRecord(ctx, e.zoneID, p.Name, p.Type, &p.Content)
		if matchErr != nil || match != nil {
			return match, errors.Wrap(matchErr, errFind)
		}
	}
	return r, errors.Wrap(err, errFind)
}

// Create creates the record with the fields the spec sets, an unset TTL as
// 1 (automatic), and records its ID as the external name.
func (e *external) Create(ctx context.Context, cr *v1alpha1.DNSRecord) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	p := cr.Spec.ForProvider
	r, err := e.client.CreateDNSRecord(ctx, e.zoneID, p.Name, p.Type, cloudflare.DNSRecordChange{
		Content:      &p.Content,
		TTL:          p.TTL,
		Proxied:      p.Proxied,
		Priority:     p.Priority,
		Comment:      p.Comment,
		FlattenCNAME: p.FlattenCNAME,
	})
	if err != nil {
		return managed.ExternalCreation{}, errors.Wrap(err, errCreate)
	}
	e.record = r
	cr.Status.AtProvider = observation(r)
	meta.SetExternalName(cr, r.ID)
	return managed.ExternalCreation{}, nil
}

// Update sends the fields the user set that differ from the record, never
// one that Observe copied from Cloudflare earlier in the same reconcile.
// Every other field keeps its live value.
func (e *external) Update(ctx context.Context, cr *v1alpha1.DNSRecord) (managed.ExternalUpdate, error) {
	if e.record == nil {
		return managed.ExternalUpdate{}, errors.New(errGone)
	}
	set := changes(reconciler.UserSet(cr.Spec.ForProvider, e.managed), e.record)
	if set == (cloudflare.DNSRecordChange{}) {
		return managed.ExternalUpdate{}, nil
	}
	r, err := e.client.EditDNSRecord(ctx, e.zoneID, e.record, set)
	if err != nil {
		return managed.ExternalUpdate{}, errors.Wrap(err, errUpdate)
	}
	e.record = r
	cr.Status.AtProvider = observation(r)
	return managed.ExternalUpdate{}, nil
}

// Delete deletes the record from Cloudflare. A record that is gone already
// is deleted.
func (e *external) Delete(ctx context.Context, cr *v1alpha1.DNSRecord) (managed.ExternalDelete, error) {
	cr.SetConditions(xpv2.Deleting())
	if e.record == nil {
		return managed.ExternalDelete{}, nil
	}
	return managed.ExternalDelete{}, errors.Wrap(e.client.DeleteDNSRecord(ctx, e.zoneID, e.record.ID), errDelete)
}

func (e *external) Disconnect(context.Context) error { return nil }

// observation is what the status shows of the record: never its ID, the
// zone ID or the account ID.
func observation(r *cloudflare.DNSRecord) v1alpha1.DNSRecordObservation {
	out := v1alpha1.DNSRecordObservation{
		Content:      r.Content,
		TTL:          ptr.To(r.TTL),
		Proxied:      ptr.To(r.Proxied),
		Priority:     copyOf(r.Priority),
		FlattenCNAME: copyOf(r.FlattenCNAME),
	}
	if r.Comment != "" {
		out.Comment = ptr.To(r.Comment)
	}
	return out
}

// copyOf returns a copy of *v, or nil.
func copyOf[T any](v *T) *T {
	if v == nil {
		return nil
	}
	return ptr.To(*v)
}

// flattened is the record's flatten_cname setting, false when Cloudflare
// does not report it: a record is not flattened unless it says so.
func flattened(r *cloudflare.DNSRecord) *bool {
	if r.FlattenCNAME == nil {
		return new(bool)
	}
	return r.FlattenCNAME
}

// drift returns the spec fields that differ from the record. A field the
// spec leaves unset is never compared. A record without a comment has the
// empty comment.
func drift(p v1alpha1.DNSRecordParameters, r *cloudflare.DNSRecord) []string {
	return reconciler.Drift(map[string]bool{
		fieldContent:      p.Content == r.Content,
		fieldTTL:          reconciler.Same(p.TTL, &r.TTL),
		fieldProxied:      reconciler.Same(p.Proxied, &r.Proxied),
		fieldPriority:     reconciler.Same(p.Priority, r.Priority),
		fieldComment:      reconciler.Same(p.Comment, &r.Comment),
		fieldFlattenCNAME: reconciler.Same(p.FlattenCNAME, flattened(r)),
	})
}

// changes returns the fields of p that differ from the record: what Update
// sends.
func changes(p v1alpha1.DNSRecordParameters, r *cloudflare.DNSRecord) cloudflare.DNSRecordChange {
	var c cloudflare.DNSRecordChange
	for _, field := range drift(p, r) {
		switch field {
		case fieldContent:
			c.Content = &p.Content
		case fieldTTL:
			c.TTL = p.TTL
		case fieldProxied:
			c.Proxied = p.Proxied
		case fieldPriority:
			c.Priority = p.Priority
		case fieldComment:
			c.Comment = p.Comment
		case fieldFlattenCNAME:
			c.FlattenCNAME = p.FlattenCNAME
		}
	}
	return c
}

// lateInitialize fills the TTL and, for a type that can be proxied, whether
// the record is proxied, from the record when the spec leaves them unset,
// and reports whether it filled either. It fills neither when the spec
// would then break a rule of the CRD, such as a proxied record with a TTL
// other than 1, because the API server would refuse it.
func lateInitialize(p *v1alpha1.DNSRecordParameters, r *cloudflare.DNSRecord) bool {
	q := *p
	filled := reconciler.Fill(&q.TTL, validTTL(r.TTL))
	if slices.Contains(proxiable, q.Type) {
		filled = reconciler.Fill(&q.Proxied, &r.Proxied) || filled
	}
	if !filled || !consistent(q) {
		return false
	}
	*p = q
	return true
}

// validTTL returns ttl when the CRD accepts it, else nil.
func validTTL(ttl int64) *int64 {
	if ttl != 1 && (ttl < 30 || ttl > 86400) {
		return nil
	}
	return &ttl
}

// consistent reports whether p keeps the CRD's rules about a proxied
// record: only some types can be proxied, its TTL is 1, and it is never
// flattened.
func consistent(p v1alpha1.DNSRecordParameters) bool {
	if p.Proxied == nil || !*p.Proxied {
		return true
	}
	return slices.Contains(proxiable, p.Type) &&
		(p.TTL == nil || *p.TTL == 1) &&
		(p.FlattenCNAME == nil || !*p.FlattenCNAME)
}
