package postgres

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/managed"
)

// Snapshots in S3 (docs/roadmap/managed-databases.md#snapshots). The log is
// sent there by the same config as to the node, as a second repository. All
// else uses a config of its own with S3 alone, so that the other place
// doesn't matter.

const (
	s3Conf  = "pgbackrest-s3.conf"
	s3CA    = "s3-ca.crt"
	tryConf = "pgbackrest-try.conf"
	tryCA   = "s3-ca-try.crt"
	// The images have none of their own
	publicCAs = toolsDir + "/ca-certificates.crt"
)

// s3Lines are the settings of S3 as repository n, whose certificate
// authority is in the file ca if it has its own.
func s3Lines(n int, s managed.S3, ca string) string {
	host, port := s.Endpoint, "443"
	if u, err := url.Parse(s.Endpoint); err == nil {
		host = u.Hostname()
		if u.Port() != "" {
			port = u.Port()
		}
	}
	// Amazon wants the bucket in the name, others mostly don't know that
	style := "path"
	if strings.HasSuffix(host, ".amazonaws.com") {
		style = "host"
	}
	trust := publicCAs
	if s.CACert != "" {
		trust = configDir + "/" + ca
	}
	var b strings.Builder
	for _, l := range [][2]string{
		{"type", "s3"}, {"path", "/" + s.Path},
		{"s3-endpoint", host}, {"storage-port", port}, {"s3-region", s.Region}, {"s3-bucket", s.Bucket}, {"s3-uri-style", style},
		{"s3-key", s.AccessKey}, {"s3-key-secret", s.SecretKey}, {"storage-ca-file", trust},
		{"cipher-type", "aes-256-cbc"}, {"cipher-pass", s.Key},
		{"retention-full-type", "time"}, {"retention-full", fmt.Sprint(s.KeepDays)}, {"bundle", "y"}, {"block", "y"},
	} {
		fmt.Fprintf(&b, "repo%d-%s=%s\n", n, l[0], l[1])
	}
	return b.String()
}

// s3File is the config with S3 alone, for snapshots.
func s3File(db managed.Spec, in managed.Instance, s managed.S3) string {
	return "# Written by Docktrine: changes here are lost\n[global]\n" + s3Lines(1, s, s3CA) + common(runtimeDir+"/lock", ioTimeout) + stanzaLines(db, in.Stanza)
}

// tryFile is the one of a test, which gives up sooner and has a lock of its
// own: a snapshot may be running. Not every command takes those as options.
func tryFile(db managed.Spec, in managed.Instance, s managed.S3, try string) string {
	return "# Written by Docktrine: removed after the test\n[global]\n" + s3Lines(1, s, tryCA) + common("/tmp/lock", 10) +
		stanzaLines(db, in.Stanza) + stanzaLines(db, try)
}

// s3Script runs pgBackRest with a config of S3's. Its errors have the whole
// request in them: as one line, they get through whole.
func s3Script(conf, script string) string {
	return `run() { gosu postgres ` + pgbackrest + ` --config=` + configDir + `/` + conf + ` "$@" 2>/tmp/err && return 0; tr '\n' ' ' </tmp/err | cut -c1-6000 >&2; exit 1; }
` + script
}

func s3Helper(db managed.Spec, in managed.Instance, conf, script string) managed.Helper {
	h := snapshotHelper(db, in, s3Script(conf, script))
	h.Network = in.Network
	return h
}

func (Driver) TryS3(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, s managed.S3) (found bool, err error) {
	random := make([]byte, 6)
	if _, err := rand.Read(random); err != nil {
		return false, err
	}
	try := "try-" + hex.EncodeToString(random)
	defer func() {
		// It has the keys in it
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		if werr := n.WriteFiles(ctx, in.Config, []managed.File{configFile(tryConf, ""), configFile(tryCA, "")}); werr != nil && err == nil {
			err = fmt.Errorf("removing the config of the test: %w", werr)
		}
	}()
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(tryConf, tryFile(db, in, s, try)), configFile(tryCA, s.CACert)}); err != nil {
		return false, fmt.Errorf("writing the config for a test: %w", err)
	}
	// Made twice: the second time reads what the first one wrote
	out, err := n.Helper(ctx, s3Helper(db, in, tryConf, `run --stanza=`+in.Stanza+` repo-ls backup/`+in.Stanza+` >/tmp/ls
if grep -qx backup.info /tmp/ls; then
	echo found
	run --stanza=`+in.Stanza+` repo-get backup/`+in.Stanza+`/backup.info >/dev/null
fi
o="--stanza=`+try+`"
run $o stanza-create
run $o stanza-create
run $o stop
run $o stanza-delete --force`))
	if err != nil {
		return false, explain(err, s)
	}
	return strings.TrimSpace(out) == "found", nil
}

func (Driver) JoinS3(ctx context.Context, n managed.Node, db managed.Spec, in managed.Instance, s managed.S3) error {
	if err := n.WriteFiles(ctx, in.Config, []managed.File{configFile(s3Conf, s3File(db, in, s)), configFile(s3CA, s.CACert)}); err != nil {
		return fmt.Errorf("writing the config for S3: %w", err)
	}
	// With a lock of its own: a snapshot on the node may be running
	_, err := n.Helper(ctx, s3Helper(db, in, s3Conf, `run --io-timeout=10 --lock-path=/tmp/lock --stanza=`+in.Stanza+` stanza-create`))
	return explain(err, s)
}

var (
	noAddress   = regexp.MustCompile(`unable to get address for '([^']+)'`)
	untrusted   = regexp.MustCompile(`unable to (?:verify certificate presented by|find hostname)[^\[]*(?:\[\d+\] )?([^*\n]*)`)
	noAnswer    = regexp.MustCompile(`(?i)unable to connect|connection (?:refused|reset|timed out)|timeout|timed out|no route to host|unexpected eof`)
	notTLS      = regexp.MustCompile(`(?i)wrong version number|packet length too long|http request|record layer failure`)
	httpFailure = regexp.MustCompile(`HTTP request failed with (\d+)(?: \(([^)]*)\))?`)
	s3Code      = regexp.MustCompile(`<Code>(\w+)</Code>`)
	wrongKey    = regexp.MustCompile(`CryptoError|unable to flush|\[029\]|\[095\]: cipher`)
)

// explain says what went wrong with S3 without pgBackRest's requests,
// answers and hints.
func explain(err error, s managed.S3) error {
	if err == nil || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	text, host := err.Error(), strings.TrimPrefix(s.Endpoint, "https://")
	if m := noAddress.FindStringSubmatch(text); m != nil {
		return fmt.Errorf("%s can't be found from the node: its name has no address", m[1])
	}
	if m := httpFailure.FindStringSubmatch(text); m != nil {
		code := ""
		if c := s3Code.FindStringSubmatch(text); c != nil {
			code = c[1]
		}
		switch {
		case code == "InvalidAccessKeyId":
			return fmt.Errorf("%s doesn't know the access key", host)
		case code == "SignatureDoesNotMatch":
			return fmt.Errorf("%s says that the secret key is wrong", host)
		case code == "NoSuchBucket" || m[1] == "404":
			return fmt.Errorf("%s has no bucket %s", host, s.Bucket)
		case m[1] == "401" || m[1] == "403":
			return fmt.Errorf("%s refuses the access key, or what it does in the bucket %s (%s)", host, s.Bucket, strings.TrimSpace(m[1]+" "+code))
		}
		return fmt.Errorf("%s answers with an error: %s", host, strings.TrimSpace(m[1]+" "+m[2]+" "+code))
	}
	if notTLS.MatchString(text) {
		return fmt.Errorf("%s doesn't speak HTTPS, and it has to", host)
	}
	if m := untrusted.FindStringSubmatch(text); m != nil {
		why := strings.Trim(m[1], " :;")
		if why == "" {
			why = "it's for another name"
		}
		return fmt.Errorf("the certificate of %s isn't trusted: %s. A private one needs the certificate of its authority", host, why)
	}
	if wrongKey.MatchString(text) {
		return managed.ErrWrongKey
	}
	if noAnswer.MatchString(text) {
		return fmt.Errorf("%s doesn't answer", host)
	}
	return plain(err)
}

var repoError = regexp.MustCompile(`^repo(\d): (?:\[\w+\] )?(.*)$`)

// pushErrors are why the last piece of the log didn't get to the node and
// to S3, from what pgBackRest left: a code, then a block for each place.
func pushErrors(out string, s3 *managed.S3) (node, remote string) {
	blocks := map[string]string{}
	at := ""
	for _, line := range strings.Split(out, "\n") {
		if m := repoError.FindStringSubmatch(line); m != nil {
			at = m[1]
			blocks[at] = m[2]
		} else if at != "" {
			blocks[at] += "\n" + line
		}
	}
	if b := blocks["2"]; b != "" && s3 != nil {
		remote = explain(errors.New(b), *s3).Error()
	}
	if b := blocks["1"]; b != "" {
		node, _, _ = strings.Cut(b, "\n")
	} else if len(blocks) == 0 {
		// About all of them
		for _, line := range strings.Split(out, "\n") {
			if line = strings.TrimSpace(line); line != "" && strings.Trim(line, "0123456789") != "" {
				return line, line
			}
		}
	}
	return node, remote
}
