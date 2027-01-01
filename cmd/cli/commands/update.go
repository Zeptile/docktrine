package commands

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/version"
	"github.com/spf13/cobra"
)

func init() {
	updateCmd := &cobra.Command{
		Use:   "update",
		Short: "Replace this CLI with the one from your Docktrine server",
		Long: `Downloads the CLI from the server you're logged in to, the same version
as the server, and puts it in place of this one. With --api-url it needs no
login.

With --check, only says whether there's an update. A CLI installed with Nix is
updated there instead: this says to which version.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			check, _ := cmd.Flags().GetBool("check")
			force, _ := cmd.Flags().GetBool("force")
			if baseURL == "" {
				return fmt.Errorf("there's no server to update from. Run \"docktrine login\" first, or give one with --api-url")
			}
			info, err := fetchServerVersion()
			if err != nil {
				return err
			}
			if info.Version == version.Version && !force {
				fmt.Printf("docktrine is up to date: %s, the same as %s.\n", version.Version, baseURL)
				return nil
			}
			if check {
				if info.Version == version.Version {
					fmt.Printf("docktrine is up to date: %s, the same as %s.\n", version.Version, baseURL)
				} else {
					fmt.Printf("The server at %s is %s; this CLI is %s.\n%s\n",
						baseURL, info.Version, version.Version, updateAdvice(info.Version))
				}
				return nil
			}
			if installedByNix() {
				if info.Version == version.Version {
					fmt.Printf("docktrine is up to date: %s, the same as %s. It was installed with Nix, so --force doesn't reinstall it.\n", version.Version, baseURL)
					return nil
				}
				return fmt.Errorf("the server at %s is %s, this CLI is %s. %s",
					baseURL, info.Version, version.Version, updateAdvice(info.Version))
			}
			return selfUpdate(info.Version)
		},
	}
	updateCmd.Flags().Bool("check", false, "Only report whether the server has a different version")
	updateCmd.Flags().Bool("force", false, "Reinstall even when the versions already match")
	rootCmd.AddCommand(updateCmd)
}

// executable is os.Executable, but not in tests.
var executable = os.Executable

// installedByNix reports whether this binary is in the Nix store, where
// nothing can be replaced: a new version comes from the flake.
func installedByNix() bool {
	exe, err := executable()
	if err != nil {
		return false
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	return strings.HasPrefix(exe, "/nix/store/")
}

// firstFlake is the first release whose flake has the CLI.
const firstFlake = "v0.5.6"

// updateAdvice says how to get the CLI of the server's version, want.
func updateAdvice(want string) string {
	if !installedByNix() {
		return `Run "docktrine update" to install the server's CLI.`
	}
	c, ok := version.Compare(want, firstFlake)
	if !ok {
		// A development build of the server has no tag to point at
		return "This CLI was installed with Nix: update it there."
	}
	if c < 0 {
		return "This CLI was installed with Nix, which has no package of " + want + " (the first is " + firstFlake + "): upgrade the server, or install the CLI from it."
	}
	return "This CLI was installed with Nix: update it there, to github:Zeptile/docktrine/" + want + "."
}

// selfUpdate downloads the server's CLI next to this binary, checks it, and
// renames it over this one, so the swap is all or nothing.
func selfUpdate(want string) error {
	exe, err := os.Executable()
	if err != nil {
		return fmt.Errorf("couldn't find this CLI's binary: %w", err)
	}
	if resolved, err := filepath.EvalSymlinks(exe); err == nil {
		exe = resolved
	}
	dir := filepath.Dir(exe)

	name := cliName(runtime.GOOS, runtime.GOARCH)
	// Windows only runs files named .exe, and the new binary runs below
	tmp, err := os.CreateTemp(dir, ".docktrine-update-*"+filepath.Ext(name))
	if err != nil {
		if errors.Is(err, fs.ErrPermission) {
			if runtime.GOOS == "windows" {
				return fmt.Errorf("can't write to %s, where docktrine is installed. "+
					"Run the update from a terminal opened as administrator", dir)
			}
			return fmt.Errorf("can't write to %s, where docktrine is installed. Run it as a user who can:\n"+
				"  sudo %s update --api-url %s", dir, exe, baseURL)
		}
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath) // a no-op once renamed

	fmt.Fprintf(os.Stderr, "Downloading %s from %s...\n", name, baseURL)
	sum, err := download(baseURL+"/cli/"+name, tmp)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	expected, err := expectedChecksum(name)
	if err != nil {
		return err
	}
	if sum != expected {
		return fmt.Errorf("the download is damaged: its checksum doesn't match the server's. Try again")
	}
	if err := os.Chmod(tmpPath, 0o755); err != nil {
		return err
	}

	// Make sure it runs here and is what the server said, before it
	// replaces anything
	out, err := exec.Command(tmpPath, "--version").Output()
	if err != nil {
		return fmt.Errorf("the downloaded CLI doesn't run on this machine: %w", err)
	}
	if !strings.Contains(string(out), want) {
		return fmt.Errorf("the server sent a CLI that says %q, not %s", strings.TrimSpace(string(out)), want)
	}

	if err := replaceBinary(tmpPath, exe, runtime.GOOS == "windows"); err != nil {
		return fmt.Errorf("couldn't replace %s: %w", exe, err)
	}
	fmt.Printf("Updated docktrine %s → %s (%s)\n", version.Version, want, exe)
	return nil
}

// cliName is the server's file name for a platform's CLI build.
func cliName(goos, goarch string) string {
	name := "docktrine-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

// replaceBinary renames newPath over exe. With moveAside (Windows, which
// won't replace a running .exe but will rename it), the old binary goes to
// exe.old first, and back if the new one can't take its place.
func replaceBinary(newPath, exe string, moveAside bool) error {
	if !moveAside {
		return os.Rename(newPath, exe)
	}
	old := exe + ".old"
	if err := os.Remove(old); err != nil && !errors.Is(err, fs.ErrNotExist) {
		// Still running since an earlier update, say in logs -f
		old = fmt.Sprintf("%s-%d", old, os.Getpid())
	}
	if err := os.Rename(exe, old); err != nil {
		return err
	}
	if err := os.Rename(newPath, exe); err != nil {
		os.Rename(old, exe)
		return err
	}
	// Fails while the old binary is still running, which it is when it
	// updated itself: removeOldBinary cleans it up on a later run
	os.Remove(old)
	return nil
}

// removeOldBinary deletes the binaries Windows updates moved aside, except
// those still running.
func removeOldBinary() {
	if runtime.GOOS != "windows" {
		return
	}
	if exe, err := os.Executable(); err == nil {
		dir, name := filepath.Split(exe)
		entries, _ := os.ReadDir(dir)
		for _, e := range entries {
			if e.Name() == name+".old" || strings.HasPrefix(e.Name(), name+".old-") {
				os.Remove(filepath.Join(dir, e.Name()))
			}
		}
	}
}

// download writes url's body to w, returning its SHA-256.
func download(url string, w io.Writer) (string, error) {
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent())
	client := &http.Client{Timeout: 5 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("couldn't download the CLI: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 1024))
		return "", fmt.Errorf("couldn't download the CLI (HTTP %d): %s", resp.StatusCode, strings.TrimSpace(string(msg)))
	}
	h := sha256.New()
	if _, err := io.Copy(io.MultiWriter(w, h), resp.Body); err != nil {
		return "", fmt.Errorf("couldn't download the CLI: %w", err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// expectedChecksum reads the binary's SHA-256 from the server's
// checksums.txt.
func expectedChecksum(name string) (string, error) {
	req, err := http.NewRequest("GET", baseURL+"/cli/checksums.txt", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent())
	resp, err := shortClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("couldn't download the checksums: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("couldn't download the checksums (HTTP %d)", resp.StatusCode)
	}
	scanner := bufio.NewScanner(io.LimitReader(resp.Body, 1<<16))
	for scanner.Scan() {
		fields := strings.Fields(scanner.Text())
		if len(fields) == 2 && fields[1] == name {
			return fields[0], nil
		}
	}
	return "", fmt.Errorf("the server has no checksum for %s", name)
}
