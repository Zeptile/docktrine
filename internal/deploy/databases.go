package deploy

import (
	"context"
	"slices"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/manifest"
)

// What docktrine.yaml's databases: does on deploy (design:
// docs/roadmap/managed-databases.md#linking-an-app). internal/managed makes
// the link; its connection string is a secret like others.

// Databases links environments to managed databases (managed.Manager).
type Databases interface {
	LinkForDeploy(ctx context.Context, spec *manifest.Spec, may func(*database.ManagedDatabase) bool, by string, fromFile bool,
		logf func(string, ...any)) (warnings []string, err error)
	// An environment was destroyed
	EnvironmentGone()
}

// SetDatabases gives deploys the managed databases.
func (d *Deployer) SetDatabases(m Databases) { d.databases = m }

// linkTimeout has room for making the database's container again.
const linkTimeout = 10 * time.Minute

func (d *Deployer) linkDatabases(spec *manifest.Spec, by string, opts startOptions, log *deployLog) error {
	if d.databases == nil || len(spec.Databases) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), linkTimeout)
	defer cancel()
	warnings, err := d.databases.LinkForDeploy(ctx, spec, opts.by.Database, by, opts.fromFile, log.Printf)
	for _, w := range warnings {
		log.Printf("WARNING: %s", w)
	}
	return err
}

// databaseOf is the managed database whose connection string goes in the
// secret key, or "".
func databaseOf(spec *manifest.Spec, key string) string {
	for _, l := range spec.Databases {
		if l.SecretName() == key {
			return l.Name
		}
	}
	return ""
}

// beforeLinks is spec for looking at it before its databases are linked:
// without the secrets that come with them.
func (d *Deployer) beforeLinks(spec *manifest.Spec) *manifest.Spec {
	if len(spec.Databases) == 0 {
		return spec
	}
	s := *spec
	s.Secrets = slices.DeleteFunc(slices.Clone(spec.Secrets), func(key string) bool { return databaseOf(spec, key) != "" })
	return &s
}
