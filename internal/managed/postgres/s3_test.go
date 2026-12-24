package postgres

import (
	"errors"
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
)

func bucket() managed.S3 {
	return managed.S3{S3Settings: database.S3Settings{Endpoint: "https://s3.example.com:9000", Region: "eu", Bucket: "backups", Path: "a/shop-db"},
		S3Keys: managed.S3Keys{AccessKey: "access", SecretKey: "secret", Key: "cipher"}, KeepDays: 30}
}

// What pgBackRest 2.60.2 says
func TestExplain(t *testing.T) {
	const request = " *** Path/Query ***:        HEAD /backups/a        *** Request Headers ***:        authorization: <redacted>        x-amz-date: <redacted>        *** Response Headers ***:        content-type: application/xml"
	for in, want := range map[string]string{
		"ERROR: [049]: unable to get address for 'nohost.test': [-2] Name does not resolve":                                        "nohost.test can't be found",
		"ERROR: [095]: unable to verify certificate presented by 's3.test:443 (172.18.0.2)': [18] self-signed certificate":         "isn't trusted: self-signed certificate. A private",
		"ERROR: [039]: HTTP request failed with 403 (Forbidden):" + request:                                                        "refuses the access key, or what it does in the bucket backups (403)",
		"ERROR: [039]: HTTP request failed with 403 (Forbidden):" + request + " <Error><Code>SignatureDoesNotMatch</Code></Error>": "secret key is wrong",
		"ERROR: [039]: HTTP request failed with 403 (Forbidden):" + request + " <Error><Code>AccessDenied</Code></Error>":          "(403 AccessDenied)",
		"ERROR: [039]: HTTP request failed with 404 (Not Found):" + request:                                                        "has no bucket backups",
		"ERROR: [039]: HTTP request failed with 503 (Slow Down):" + request:                                                        "answers with an error: 503 Slow Down",
		"ERROR: [049]: unable to connect to 's3.test:443 (172.18.0.2)': [111] Connection refused":                                  "s3.example.com:9000 doesn't answer",
		"ERROR: [101]: TLS error [1:167772427] wrong version number":                                                               "doesn't speak HTTPS",
		"ERROR: [095]: unable to flush": managed.ErrWrongKey.Error(),
		"ERROR: [095]: unable to load info file '/a' or '/a.copy':  CryptoError: unable to flush HINT: is or was the repo encrypted?": managed.ErrWrongKey.Error(),
		"ERROR: [041]: unable to open file '/a' HINT: is it there?":                                                                   "unable to open file '/a'",
	} {
		got := explain(errors.New(in), bucket()).Error()
		if !strings.Contains(got, want) || strings.Contains(got, "***") || strings.Contains(got, "HINT") {
			t.Errorf("%s\n is %q, want %q", in, got, want)
		}
	}
}

func TestPushErrors(t *testing.T) {
	s := bucket()
	const load = "[HostConnectError] unable to load info file '/pre/archive.info' or '/pre/archive.info.copy':\nHostConnectError: unable to connect to 's3.test:443': [111] Connection refused\nHINT: archive.info cannot be opened"
	node, remote := pushErrors("104\narchive-push command encountered error(s):\nrepo2: "+load, &s)
	if node != "" || remote != "s3.example.com:9000 doesn't answer" {
		t.Errorf("S3 alone: %q %q", node, remote)
	}
	node, remote = pushErrors("104\narchive-push command encountered error(s):\nrepo1: [FileOpenError] unable to open file\nrepo2: "+load, &s)
	if node != "unable to open file" || remote != "s3.example.com:9000 doesn't answer" {
		t.Errorf("both: %q %q", node, remote)
	}
	if node, remote = pushErrors("55\nsomething else\nmore", &s); node != "something else" || remote != node {
		t.Errorf("about neither: %q %q", node, remote)
	}
}

func TestS3Config(t *testing.T) {
	db, in := managed.Spec{Version: "18"}, managed.Instance{Stanza: "0011"}
	s := bucket()
	both := backrestFile(db, in, managed.Places{KeepDays: 7, S3: &s})
	for _, want := range []string{"repo1-retention-full=7\n", "repo2-s3-endpoint=s3.example.com\n", "repo2-storage-port=9000\n", "repo2-path=/a/shop-db\n",
		"repo2-cipher-type=aes-256-cbc\n", "repo2-cipher-pass=cipher\n", "repo2-retention-full=30\n", "repo2-s3-uri-style=path\n", "repo2-storage-ca-file=" + publicCAs + "\n", "archive-async=y\n"} {
		if !strings.Contains(both, want) {
			t.Errorf("lacks %q", want)
		}
	}
	if strings.Contains(both, "archive-push-queue-max=") {
		t.Error("the log can be dropped")
	}
	s.Endpoint, s.CACert = "https://s3.eu-west-1.amazonaws.com", "PEM"
	if alone := s3File(db, in, s); strings.Contains(alone, "repo2") || strings.Contains(alone, "path="+snapshots) ||
		!strings.Contains(alone, "repo1-s3-uri-style=host\n") || !strings.Contains(alone, "repo1-storage-ca-file="+configDir+"/"+s3CA+"\n") {
		t.Errorf("S3 alone:\n%s", alone)
	}
	// Without S3 its keys don't stay on the node
	for _, f := range placeFiles(db, in, managed.Places{KeepDays: 7}) {
		if f.Name != backrestConf && f.Name != nodeConf && f.Data != "" || strings.Contains(f.Data, "repo2") {
			t.Errorf("without S3: %s %s", f.Name, f.Data)
		}
	}
}
