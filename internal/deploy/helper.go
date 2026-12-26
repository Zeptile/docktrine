package deploy

import (
	"context"
	"strings"

	"github.com/docker/docker/client"
)

// HelperImage is the image of the short-lived helper containers Docktrine
// runs on nodes. Other packages use it for their own helpers so a node only
// ever needs the one image.
const HelperImage = helperImage

// EnsureHelperImage pulls the helper image on the node if it's missing.
func EnsureHelperImage(ctx context.Context, cli *client.Client) error {
	return ensureImage(ctx, cli, helperImage)
}

// EnsureImage pulls a public image on the node if it's missing.
func EnsureImage(ctx context.Context, cli *client.Client, ref string) error {
	return ensureImage(ctx, cli, ref)
}

// RunHelper runs cmd in a helper container on the node, with binds and no
// network, and returns what it printed. It may read and remove any file in
// the binds.
func RunHelper(ctx context.Context, cli *client.Client, binds []string, cmd ...string) (string, error) {
	return runHelper(ctx, cli, removesFiles, binds, cmd...)
}

// DatabasePrefix starts the names of managed databases' containers, volumes
// and networks. An app's can't: app names have no dots.
const DatabasePrefix = "docktrine-db."

// IsDatabaseVolume says whether a volume is a managed database's. Whatever
// handles apps' volumes (backups, restores, purges, imports) leaves those
// alone.
func IsDatabaseVolume(name string) bool {
	return strings.HasPrefix(name, DatabasePrefix)
}
