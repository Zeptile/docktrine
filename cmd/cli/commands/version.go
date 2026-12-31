package commands

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/version"
	"github.com/spf13/cobra"
)

// userAgent identifies the CLI and its version to the server.
func userAgent() string {
	return "docktrine-cli/" + version.Version
}

// serverVersion is what GET /api/version answers.
type serverVersion struct {
	Version string `json:"version"`
	Commit  string `json:"commit"`
	MinCLI  string `json:"min_cli"`
}

func (v serverVersion) String() string {
	if v.Commit == "" || strings.Contains(v.Version, v.Commit) {
		return v.Version
	}
	return v.Version + " (" + v.Commit + ")"
}

var shortClient = &http.Client{Timeout: 15 * time.Second}

// fetchServerVersion asks the server its version. It needs no API key.
func fetchServerVersion() (*serverVersion, error) {
	req, err := http.NewRequest("GET", baseURL+"/api/version", nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Accept", "application/json")
	resp, err := shortClient.Do(req)
	if err != nil {
		return nil, unreachableError(baseURL, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		// Docktrine before versioning answers 404, or the SPA's HTML
		return nil, fmt.Errorf("%s didn't say its version (HTTP %d): is it Docktrine, and is it older than this CLI?", baseURL, resp.StatusCode)
	}
	var v serverVersion
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&v); err != nil || v.Version == "" {
		return nil, fmt.Errorf("%s didn't say its version: is it Docktrine?", baseURL)
	}
	return &v, nil
}

var (
	// Checked once per run: the first response decides
	versionChecked bool
	// os.Exit, but not in tests
	exit = os.Exit
)

// checkServerVersion compares the server's version, from a response's
// header, with this CLI's. Released versions that differ get one warning;
// a CLI older than the server's oldest supported CLI is refused. Dev builds
// aren't compared.
func checkServerVersion(resp *http.Response) error {
	if versionChecked {
		return nil
	}
	theirs := resp.Header.Get(version.Header)
	if theirs == "" {
		return nil
	}
	return compareWithServer(theirs, nil)
}

// checkBeforeWrite checks the server's version before a run's first
// request that changes something, so a CLI too old for the server is
// refused before the change instead of after it. Reads are checked from
// their response, at no extra cost.
func checkBeforeWrite(method string) error {
	if versionChecked || method == http.MethodGet || method == http.MethodHead || !version.IsRelease() {
		return nil
	}
	info, err := fetchServerVersion()
	if err != nil {
		// Left to the response's header, as for reads
		return nil
	}
	return compareWithServer(info.Version, info)
}

// compareWithServer does the comparison for the server version theirs.
// info is what /api/version said, if it's been asked already.
func compareWithServer(theirs string, info *serverVersion) error {
	versionChecked = true
	cmp, ok := version.Compare(version.Version, theirs)
	if !ok || cmp == 0 {
		return nil
	}
	if cmp < 0 {
		// Only behind the server can it be too old: ask what it supports
		if info == nil {
			info, _ = fetchServerVersion()
		}
		if info != nil {
			if c, ok := version.Compare(version.Version, info.MinCLI); ok && c < 0 {
				return fmt.Errorf("this CLI is %s, too old for the server at %s (%s needs %s or later).\n%s",
					version.Version, baseURL, theirs, info.MinCLI, updateAdvice(theirs))
			}
		}
	}
	advice := `Run "docktrine update".`
	if installedByNix() {
		advice = updateAdvice(theirs)
	}
	fmt.Fprintf(os.Stderr, "warning: server is %s, this CLI is %s. %s\n", theirs, version.Version, advice)
	return nil
}

func init() {
	versionCmd := &cobra.Command{
		Use:   "version",
		Short: "Show the CLI's version, and the server's",
		Long: `Shows this CLI's version and, when you're logged in, the server's, and
whether they match. Needs no API key.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			fmt.Printf("CLI     %s\n", version.String())
			if baseURL == "" {
				fmt.Println("Server  not logged in (run \"docktrine login\")")
				return nil
			}
			info, err := fetchServerVersion()
			if err != nil {
				fmt.Printf("Server  %s\n", baseURL)
				return err
			}
			fmt.Printf("Server  %s at %s\n\n", info, baseURL)
			if info.Version == version.Version {
				fmt.Println("They match.")
				return nil
			}
			fmt.Println("They differ. " + updateAdvice(info.Version))
			if c, ok := version.Compare(version.Version, info.MinCLI); ok && c < 0 {
				fmt.Printf("This CLI is too old for the server, which needs %s or later: until you update, other commands refuse to run.\n", info.MinCLI)
			}
			return nil
		},
	}
	rootCmd.AddCommand(versionCmd)
}
