// Package npmmove is what `install.sh --migrate-npm` runs from the
// Docktrine image (docktrine-api migrate-npm ...): it reads NPM, edits
// compose files, and compares how hostnames answer. The installer does what
// needs the host: containers, backups, the firewall, going back.
//
// Nothing here prints NPM's password or an API key.
package npmmove

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/lb/gateway"
)

// Marker is in every binary that has this command: the installer looks for
// it in an image before running it, since older ones start the server
// whatever the arguments.
const Marker = "docktrine-migrate-npm-v1"

// KeyName is the temporary API key's name.
const KeyName = "install.sh migrate-npm (temporary)"

// Exit codes the installer tells apart.
const (
	exitError = 1
	// The hostname answered worse and is back on NPM; or, for compare,
	// some hostnames answer worse
	exitWorse = 10
	// The hostname answered worse, and going back to NPM didn't fix it
	exitStuck = 11
)

type exitCode struct {
	code int
	msg  string
}

func (e exitCode) Error() string { return e.msg }

// Main runs one step and returns the process's exit code.
func Main(args []string) int {
	err := run(context.Background(), args, os.Stdin, os.Stdout)
	if err == nil {
		return 0
	}
	if err.Error() != "" {
		fmt.Fprintln(os.Stderr, err)
	}
	var e exitCode
	if errors.As(err, &e) {
		return e.code
	}
	return exitError
}

func run(ctx context.Context, args []string, in io.Reader, out io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: docktrine-api migrate-npm <step>; install.sh --migrate-npm runs these")
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	state := fs.String("state", "/state", "where plan.json, baseline.json and moves.json are")
	data := fs.String("data", "/data", "Docktrine's data/, read only")
	only := fs.String("only", "", "only these hostnames, comma separated")
	skip := fs.String("skip", "", "not these hostnames, comma separated")
	service := fs.String("service", "", "the compose service")
	httpPort := fs.String("http", "", "port 80's address: [ip:]port")
	httpsPort := fs.String("https", "", "port 443's address: [ip:]port")
	networks := fs.String("networks", "", "networks the container is on, comma separated")
	socket := fs.Bool("socket", true, "add the Docker socket")
	unit := fs.String("unit", "", "the move's id, from moves")
	wait := fs.Duration("wait", 45*time.Second, "how long hostnames get to answer as before")
	certWait := fs.Duration("cert-wait", 2*time.Minute, "how long a certificate may take")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	s := &store{dir: *state}
	switch args[0] {
	case "version":
		fmt.Fprintln(out, Marker)
		return nil
	case "lb-image":
		fmt.Fprintln(out, gateway.OptionsFromEnv().Image)
		return nil
	case "plan":
		return planStep(ctx, s, *data, splitList(*only), splitList(*skip))
	case "reach":
		return reachStep(ctx, s)
	case "report":
		return reportStep(s, out)
	case "facts":
		return factsStep(s, out)
	case "baseline":
		return baselineStep(ctx, s)
	case "compare":
		return compareStep(ctx, s, *wait, *certWait, out)
	case "firewall":
		return firewallStep(ctx)
	case "edit-npm":
		return editFilter(in, out, func(src []byte) ([]byte, error) {
			return EditNPMPorts(src, *service, *httpPort, *httpsPort)
		})
	case "edit-docktrine":
		return editFilter(in, out, func(src []byte) ([]byte, error) {
			return AddMounts(src, *socket)
		})
	case "check-config":
		return checkConfigStep(s, *service, splitList(*networks))
	case "moves":
		return movesStep(s, out)
	case "move":
		return moveStep(ctx, s, *unit, *certWait, out)
	case "unmove":
		return unmoveStep(ctx, s, out)
	case "import":
		return newAPI().post(ctx, "/lb/import", nil, nil)
	case "key":
		return keyStep(out, true)
	case "drop-key":
		return keyStep(out, false)
	}
	return fmt.Errorf("unknown step %q", args[0])
}

func editFilter(in io.Reader, out io.Writer, edit func([]byte) ([]byte, error)) error {
	src, err := io.ReadAll(in)
	if err != nil {
		return err
	}
	res, err := edit(src)
	if err != nil {
		return err
	}
	_, err = out.Write(res)
	return err
}

// keyStep runs inside Docktrine's own container: it removes the temporary
// key, one a killed run left too, and with create makes a new one.
func keyStep(out io.Writer, create bool) error {
	db, err := database.NewDatabaseConnection()
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(`DELETE FROM api_keys WHERE name = ?`, KeyName); err != nil {
		return err
	}
	if !create {
		return nil
	}
	// Removed at the end; one a killed run leaves behind dies by itself
	week := 7
	key, err := db.CreateLimitedAPIKey(KeyName, nil, database.KeyLimits{ExpiresInDays: &week})
	if err != nil {
		return err
	}
	fmt.Fprintln(out, key.Key)
	return nil
}

// store reads and writes the migration's files.
type store struct{ dir string }

func (s *store) read(name string, v any) error {
	data, err := os.ReadFile(filepath.Join(s.dir, name))
	if err != nil {
		return err
	}
	return json.Unmarshal(data, v)
}

// write replaces the file at once, so a killed run never leaves half of it.
func (s *store) write(name string, v any) error {
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(s.dir, "."+name+".tmp")
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(s.dir, name))
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.ToLower(strings.TrimSpace(p)); p != "" {
			out = append(out, p)
		}
	}
	return out
}
