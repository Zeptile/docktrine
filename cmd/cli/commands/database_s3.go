package commands

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/spf13/cobra"
)

type databaseS3 struct {
	databaseSnapshots
	NewKey *managed.NewS3Key `json:"new_key"`
}

func databaseS3Command() *cobra.Command {
	s3 := &cobra.Command{
		Use:   "s3",
		Short: "Send a database's snapshots to S3 too",
		Long: `Keeps a second copy of a database's snapshots and log in S3-compatible
storage, encrypted before it leaves the node. It outlives the node, and is
at most a minute behind.`,
	}
	set := &cobra.Command{
		Use:   "set <name>",
		Short: "Set S3 up, or change it",
		Long: `Tests the storage from the database's node, and then sends snapshots and the
log there. It asks for the secret key. What you leave out stays as it is.

A new one gets an encryption key. Save it: without it and without Docktrine
nobody can read the snapshots. It's asked for once more before anything is
sent; with --save-key it's written to a file instead.

  docktrine db s3 set shop-db --endpoint https://s3.example.com --bucket backups --access-key AKIA...
  docktrine db s3 set shop-db --keep-days 60`,
		Args: cobra.ExactArgs(1),
		RunE: setDatabaseS3,
	}
	f := set.Flags()
	f.String("endpoint", "", "Address of the storage, https://s3.example.com")
	f.String("bucket", "", "Bucket")
	f.String("region", "", "Region (default us-east-1)")
	f.String("path", "", "Folder in the bucket (default the database's name)")
	f.String("access-key", "", "Access key")
	f.String("secret-key-file", "", "File with the secret key, or - for standard input, instead of asking")
	f.String("ca-cert", "", "File with the certificate authority of storage with a private certificate; none for the public ones")
	f.String("key-file", "", "File with the encryption key of snapshots that are there already")
	f.String("save-key", "", "Write the new encryption key to this file, and don't ask for it")
	f.Int("keep-days", 0, "Keep them for this many days, 1 to 365 (default 30)")
	f.String("at", "", "Take one every day at this time, like 03:00, in this computer's time zone")

	test := &cobra.Command{
		Use:   "test <name>",
		Short: "Test the storage from the database's node",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := apiJSON("POST", databasePath(args[0])+"/snapshots/s3/test", nil, nil); err != nil {
				return err
			}
			fmt.Println("It works: wrote, read and deleted a small file")
			return nil
		},
	}
	remove := &cobra.Command{
		Use:   "remove <name>",
		Short: "Stop sending to S3 and forget its keys. What is there stays",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if yes, _ := cmd.Flags().GetBool("yes"); !yes && !confirm(fmt.Sprintf("Stop sending the snapshots of %s to S3? What is in the bucket stays, and only the encryption key you saved opens it.", args[0])) {
				return errors.New("cancelled")
			}
			if err := apiJSON("DELETE", databasePath(args[0])+"/snapshots/s3", nil, nil); err != nil {
				return err
			}
			fmt.Printf("%s doesn't send to S3 any more. What is in the bucket is still there\n", args[0])
			return nil
		},
	}
	remove.Flags().BoolP("yes", "y", false, "Don't ask")
	s3.AddCommand(set, test, remove)
	return s3
}

func fileFlag(cmd *cobra.Command, flag string) (string, error) {
	path, _ := cmd.Flags().GetString(flag)
	if path == "" {
		return "", nil
	}
	var data []byte
	var err error
	if path == "-" {
		data, err = io.ReadAll(io.LimitReader(cmd.InOrStdin(), 1<<16))
	} else {
		data, err = os.ReadFile(path)
	}
	if err != nil {
		return "", fmt.Errorf("--%s: %w", flag, err)
	}
	if len(bytes.TrimSpace(data)) == 0 {
		return "", fmt.Errorf("--%s: %s is empty", flag, path)
	}
	return strings.TrimSpace(string(data)), nil
}

func setDatabaseS3(cmd *cobra.Command, args []string) error {
	name, f := args[0], cmd.Flags()
	path := databasePath(name) + "/snapshots"
	var req managed.S3Request
	for flag, to := range map[string]*string{"endpoint": &req.Endpoint, "bucket": &req.Bucket, "region": &req.Region, "path": &req.Path, "access-key": &req.AccessKey} {
		*to, _ = f.GetString(flag)
	}
	req.KeepDays, _ = f.GetInt("keep-days")
	if f.Changed("keep-days") && req.KeepDays < 1 {
		return errors.New("--keep-days: keep them for a day at least")
	}
	var err error
	if at, _ := f.GetString("at"); at != "" {
		if req.DailyAt, err = utcTimeOfDay(at, time.Now()); err != nil {
			return err
		}
	}
	if ca, _ := f.GetString("ca-cert"); ca == "none" {
		req.CACert = ca
	} else if req.CACert, err = fileFlag(cmd, "ca-cert"); err != nil {
		return err
	}
	if req.Key, err = fileFlag(cmd, "key-file"); err != nil {
		return err
	}
	// The whole text that was saved will do too
	if _, rest, ok := strings.Cut(req.Key, "Encryption key:"); ok {
		req.Key, _, _ = strings.Cut(strings.TrimSpace(rest), "\n")
	}
	if req.SecretKey, err = fileFlag(cmd, "secret-key-file"); err != nil {
		return err
	}

	var now databaseSnapshots
	if err := apiJSON("GET", path, nil, &now); err != nil {
		return err
	}
	var had *managed.TargetStatus
	for i := range now.Targets {
		if now.Targets[i].Kind == database.TargetS3 {
			had = &now.Targets[i]
		}
	}
	if had == nil && (req.Endpoint == "" || req.Bucket == "" || req.AccessKey == "") {
		return errors.New("a new one needs --endpoint, --bucket and --access-key")
	}
	save, _ := f.GetString("save-key")
	if (had == nil || had.Unconfirmed) && req.Key == "" && save == "" && !stdinIsTerminal() {
		return errors.New("there is nobody to show the encryption key to: give --save-key, a file to write it to")
	}
	if save != "" {
		// Before anything is made that needs it
		if _, err := os.Stat(save); err == nil {
			return fmt.Errorf("--save-key: %s is there already", save)
		} else if _, err := os.Stat(filepath.Dir(save)); err != nil {
			return fmt.Errorf("--save-key: %w", err)
		}
	}
	if req.SecretKey == "" && req.AccessKey != "" {
		if !stdinIsTerminal() {
			return errors.New("give the secret key with --secret-key-file")
		}
		if req.SecretKey, err = readSecret("Secret key (it won't show): "); err != nil {
			return err
		}
		if strings.TrimSpace(req.SecretKey) == "" {
			return errors.New("no secret key given")
		}
	}

	fmt.Println("Testing it from the database's node")
	var made databaseS3
	if err := apiJSON("PUT", path+"/s3", req, &made); err != nil {
		return err
	}
	if made.NewKey != nil {
		if err := keepS3Key(cmd.OutOrStdout(), path, name, save, made.NewKey, func() (string, error) {
			return readSecret("Paste the encryption key from where you saved it (it won't show): ")
		}); err != nil {
			return err
		}
	}
	fmt.Printf("Snapshots of %s go to S3. See how it goes with: docktrine db snapshots %s\n", name, name)
	return nil
}

// keepS3Key doesn't begin before the key is saved: in a file, or by whoever
// is asked for it again.
func keepS3Key(w io.Writer, path, name, save string, key *managed.NewS3Key, ask func() (string, error)) error {
	given := key.Key
	if save != "" {
		file, err := os.OpenFile(save, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err == nil {
			_, err = file.WriteString(key.Recovery)
			err = errors.Join(err, file.Close())
		}
		if err != nil {
			return fmt.Errorf("the key wasn't saved, so nothing is sent to S3: %w", err)
		}
		fmt.Fprintf(w, "The encryption key is in %s. Keep it somewhere else than on the server\n", save)
	} else {
		fmt.Fprintf(w, "\n%s\nSAVE THIS NOW: the key isn't shown again.\n\n", key.Recovery)
		var err error
		if given, err = ask(); err != nil {
			return err
		}
	}
	if err := apiJSON("POST", path+"/s3/confirm", map[string]string{"key": given}, nil); err != nil {
		return fmt.Errorf("%w\nNothing is sent yet. For a new key: docktrine db s3 set %s", err, name)
	}
	return nil
}
