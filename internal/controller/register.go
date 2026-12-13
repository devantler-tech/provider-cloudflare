// SPDX-FileCopyrightText: 2026 The devantler-tech Authors and The Crossplane Authors
//
// SPDX-License-Identifier: Apache-2.0

// Package controller registers every controller of provider-cloudflare.
package controller

import (
	"github.com/crossplane/crossplane-runtime/v2/pkg/controller"
	ctrl "sigs.k8s.io/controller-runtime"

	"github.com/devantler-tech/provider-cloudflare/internal/clients/cloudflare"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/accounttoken"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/botmanagement"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/config"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/dnsrecord"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/r2bucket"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/r2bucketlifecycle"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/r2bucketlock"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/r2manageddomain"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/zone"
	"github.com/devantler-tech/provider-cloudflare/internal/controller/zonesetting"
)

// SetupGated adds every Cloudflare controller to the manager. Managed
// resource controllers start once their CRD is established (safe-start).
func SetupGated(mgr ctrl.Manager, o controller.Options, s cloudflare.Settings) error {
	if err := config.Setup(mgr, o); err != nil {
		return err
	}
	for _, setup := range []func(ctrl.Manager, controller.Options, cloudflare.Settings) error{
		zonesetting.SetupGated,
		botmanagement.SetupGated,
		zone.SetupGated,
		r2bucket.SetupGated,
		r2bucketlock.SetupGated,
		r2bucketlifecycle.SetupGated,
		r2manageddomain.SetupGated,
		accounttoken.SetupGated,
		dnsrecord.SetupGated,
	} {
		if err := setup(mgr, o, s); err != nil {
			return err
		}
	}
	return nil
}
