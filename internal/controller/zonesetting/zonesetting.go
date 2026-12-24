// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package zonesetting reconciles ZoneSetting managed resources with the
// settings of Cloudflare zones.
package zonesetting

import (
	"context"
	"encoding/json"
	"maps"
	"reflect"

	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	"github.com/crossplane/crossplane-runtime/v2/pkg/errors"
	"github.com/crossplane/crossplane-runtime/v2/pkg/meta"
	"github.com/crossplane/crossplane-runtime/v2/pkg/reconciler/managed"
	xpv2 "github.com/crossplane/crossplane/apis/v2/core/v2"
	apiextensionsv1 "k8s.io/apiextensions-apiserver/pkg/apis/apiextensions/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-cloudflare/apis/v1alpha1"
	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/reconciler"
)

const (
	errExternalName = "the crossplane.io/external-name annotation is not this ZoneSetting's spec.forProvider.settingId %q"
	errZone         = "cannot find the zone"
	errGet          = "cannot get zone setting %s"
	errCreate       = "cannot set zone setting %s"
	errUpdate       = "cannot update zone setting %s"
	errValue        = "spec.forProvider.value is not valid JSON"
	errCompare      = "cannot compare zone setting %s"
)

// SetupGated adds a controller that reconciles ZoneSettings once their CRD
// exists.
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	return reconciler.SetupGated(mgr, o, reconciler.Kind{
		GroupKind: v1alpha1.ZoneSettingGroupKind,
		GVK:       v1alpha1.ZoneSettingGroupVersionKind,
		Object:    &v1alpha1.ZoneSetting{},
		List:      &v1alpha1.ZoneSettingList{},
		Options: []managed.ReconcilerOption{
			managed.WithTypedExternalConnector[*v1alpha1.ZoneSetting](&reconciler.Connector[*v1alpha1.ZoneSetting]{
				Kube:     mgr.GetClient(),
				Usage:    reconciler.NewUsageTracker(mgr.GetClient()),
				Settings: s,
				External: NewExternal,
			}),
		},
	})
}

// NewExternal returns the external client of ZoneSettings.
func NewExternal(c *cloudflare.Client) managed.TypedExternalClient[*v1alpha1.ZoneSetting] {
	return &external{client: c}
}

// external is connected once per reconcile. It keeps the zone ID, which must
// never reach the managed resource, and the setting Observe saw.
type external struct {
	client *cloudflare.Client
	zoneID string
	live   *cloudflare.Setting
}

// Observe reads the setting. Every zone always has every setting, so the
// setting is reported missing only until Create has recorded the setting ID
// as the external name, and while the ZoneSetting is being deleted: Delete
// changes nothing in Cloudflare, so there is nothing to wait for.
func (e *external) Observe(ctx context.Context, cr *v1alpha1.ZoneSetting) (managed.ExternalObservation, error) {
	if meta.WasDeleted(cr) {
		return managed.ExternalObservation{}, nil
	}
	p := cr.Spec.ForProvider
	if err := reconciler.CheckExternalName(cr, p.SettingID, errExternalName); err != nil {
		return managed.ExternalObservation{}, err
	}
	if err := e.observe(ctx, cr); err != nil {
		return managed.ExternalObservation{}, err
	}
	if meta.GetExternalName(cr) == "" {
		return managed.ExternalObservation{}, reconciler.CheckEnforced(cr, p.SettingID)
	}
	cr.SetConditions(xpv2.Available())
	same, err := matches(p.Value, e.live.Value)
	if err != nil {
		return managed.ExternalObservation{}, errors.Wrapf(err, errCompare, p.SettingID)
	}
	obs := managed.ExternalObservation{ResourceExists: true, ResourceUpToDate: same}
	if !same {
		obs.Diff = "value"
	}
	return obs, nil
}

// observe resolves the zone and reads the setting into the status.
func (e *external) observe(ctx context.Context, cr *v1alpha1.ZoneSetting) error {
	p := cr.Spec.ForProvider
	id, err := e.client.ZoneID(ctx, p.ZoneName)
	if err != nil {
		return errors.Wrap(err, errZone)
	}
	e.zoneID = id
	s, err := e.client.GetSetting(ctx, id, p.SettingID)
	if err != nil {
		return errors.Wrapf(err, errGet, p.SettingID)
	}
	e.live = s
	cr.Status.AtProvider = observation(s)
	return nil
}

// Create sets the value, unless the setting has it already, and records the
// setting ID as the external name.
func (e *external) Create(ctx context.Context, cr *v1alpha1.ZoneSetting) (managed.ExternalCreation, error) {
	cr.SetConditions(xpv2.Creating())
	if err := e.set(ctx, cr); err != nil {
		return managed.ExternalCreation{}, errors.Wrapf(err, errCreate, cr.Spec.ForProvider.SettingID)
	}
	meta.SetExternalName(cr, cr.Spec.ForProvider.SettingID)
	return managed.ExternalCreation{}, nil
}

// Update sets the value.
func (e *external) Update(ctx context.Context, cr *v1alpha1.ZoneSetting) (managed.ExternalUpdate, error) {
	return managed.ExternalUpdate{}, errors.Wrapf(e.set(ctx, cr), errUpdate, cr.Spec.ForProvider.SettingID)
}

// Delete changes nothing: Cloudflare has no API to delete or reset a zone
// setting, so the setting keeps the value it has.
func (e *external) Delete(context.Context, *v1alpha1.ZoneSetting) (managed.ExternalDelete, error) {
	return managed.ExternalDelete{}, nil
}

func (e *external) Disconnect(context.Context) error { return nil }

// set sends the desired value when the setting does not have it already. An
// object value is merged onto the live one, so that the keys the spec leaves
// out keep their values even if Cloudflare replaces the whole object. It reads
// the setting again first, so that the write keeps what changed in Cloudflare
// since Observe.
func (e *external) set(ctx context.Context, cr *v1alpha1.ZoneSetting) error {
	if err := e.observe(ctx, cr); err != nil {
		return err
	}
	p := cr.Spec.ForProvider
	same, err := matches(p.Value, e.live.Value)
	if err != nil || same {
		return err
	}
	value, err := merged(p.Value, e.live.Value)
	if err != nil {
		return err
	}
	s, err := e.client.EditSetting(ctx, e.zoneID, p.SettingID, value)
	if err != nil {
		return err
	}
	e.live = s
	cr.Status.AtProvider = observation(s)
	return nil
}

func observation(s *cloudflare.Setting) v1alpha1.ZoneSettingObservation {
	out := v1alpha1.ZoneSettingObservation{
		ID:       s.ID,
		Value:    &apiextensionsv1.JSON{Raw: append([]byte(nil), s.Value...)},
		Editable: s.Editable,
	}
	if !s.ModifiedOn.IsZero() {
		out.ModifiedOn = &metav1.Time{Time: s.ModifiedOn}
	}
	return out
}

// decode returns the desired and the live value as JSON values.
func decode(want apiextensionsv1.JSON, live json.RawMessage) (w, l any, err error) {
	if json.Unmarshal(want.Raw, &w) != nil {
		return nil, nil, errors.New(errValue)
	}
	if err := json.Unmarshal(live, &l); err != nil {
		return nil, nil, err
	}
	return w, l, nil
}

// matches reports whether the live value is the desired one. Strings,
// booleans, numbers and arrays must be equal. An object matches when every
// key it sets matches the live object's: keys it leaves out are not managed.
func matches(want apiextensionsv1.JSON, live json.RawMessage) (bool, error) {
	w, l, err := decode(want, live)
	if err != nil {
		return false, err
	}
	return subset(w, l), nil
}

func subset(want, live any) bool {
	wm, ok := want.(map[string]any)
	if !ok {
		return reflect.DeepEqual(want, live)
	}
	lm, ok := live.(map[string]any)
	if !ok {
		return false
	}
	for k, wv := range wm {
		lv, ok := lm[k]
		if !ok || !subset(wv, lv) {
			return false
		}
	}
	return true
}

// merged returns the value to send: the desired value, or for an object the
// live object with the desired keys merged onto it.
func merged(want apiextensionsv1.JSON, live json.RawMessage) (json.RawMessage, error) {
	w, l, err := decode(want, live)
	if err != nil {
		return nil, err
	}
	wm, ok := w.(map[string]any)
	if _, isMap := l.(map[string]any); !ok || !isMap {
		// Send the value as the spec spells it.
		return json.RawMessage(want.Raw), nil
	}
	return json.Marshal(merge(wm, l))
}

func merge(want, live any) any {
	wm, ok := want.(map[string]any)
	lm, isMap := live.(map[string]any)
	if !ok || !isMap {
		return want
	}
	out := maps.Clone(lm)
	for k, wv := range wm {
		out[k] = merge(wv, lm[k])
	}
	return out
}
