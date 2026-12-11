package handlers

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/version"
	"github.com/Zeptile/docktrine/scripts"
	"github.com/gofiber/fiber/v2"
)

// The CLI binaries the server hands out, one per platform. The image builds
// them from the same source and version as the API, so a CLI installed or
// updated from a server always matches it.
var (
	cliFiles = []string{
		"docktrine-darwin-arm64", "docktrine-darwin-amd64",
		"docktrine-linux-amd64", "docktrine-linux-arm64",
		"docktrine-windows-amd64.exe", "docktrine-windows-arm64.exe",
	}
	cliFilePattern = regexp.MustCompile(`^docktrine-((darwin|linux)-(amd64|arm64)|windows-(amd64|arm64)\.exe)$`)
)

// CLIDir is where the CLI binaries are: DOCKTRINE_CLI_DIR, else ./cli (the
// image's /app/cli), else ./dist, where `./build.sh cli` puts them.
func CLIDir() string {
	if dir := os.Getenv("DOCKTRINE_CLI_DIR"); dir != "" {
		return dir
	}
	if fi, err := os.Stat("cli"); err == nil && fi.IsDir() {
		return "cli"
	}
	return "dist"
}

// CLIFiles serves the CLI binaries in a directory, their checksums and the
// script that installs them.
type CLIFiles struct {
	dir string

	mu   sync.Mutex
	sums map[string]cliSum
}

// A checksum, kept until the file changes
type cliSum struct {
	size    int64
	modTime time.Time
	sum     string
}

func NewCLIFiles(dir string) *CLIFiles {
	return &CLIFiles{dir: dir, sums: map[string]cliSum{}}
}

// checksum is the file's SHA-256, computed on first use.
func (f *CLIFiles) checksum(name string) (string, error) {
	path := filepath.Join(f.dir, name)
	fi, err := os.Stat(path)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if s, ok := f.sums[name]; ok && s.size == fi.Size() && s.modTime.Equal(fi.ModTime()) {
		return s.sum, nil
	}
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	h := sha256.New()
	if _, err := io.Copy(h, file); err != nil {
		return "", err
	}
	sum := hex.EncodeToString(h.Sum(nil))
	f.sums[name] = cliSum{size: fi.Size(), modTime: fi.ModTime(), sum: sum}
	return sum, nil
}

func noCLI(c *fiber.Ctx, what string) error {
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.Status(404).SendString(fmt.Sprintf(
		"This Docktrine server has no %s. Servers run from the Docktrine image include the CLI; "+
			"from source, build it with `./build.sh cli` (or set DOCKTRINE_CLI_DIR).\n", what))
}

// Binary serves a CLI binary: GET /cli/docktrine-<os>-<arch> (with .exe
// on Windows), or
// /cli/checksums.txt for their SHA-256 sums.
func (f *CLIFiles) Binary(c *fiber.Ctx) error {
	name := c.Params("file")
	if name == "checksums.txt" {
		return f.Checksums(c)
	}
	if !cliFilePattern.MatchString(name) {
		c.Set(fiber.HeaderCacheControl, "no-store")
		return c.Status(404).SendString(fmt.Sprintf(
			"No such CLI build. There are: %s.\n", strings.Join(cliFiles, ", ")))
	}
	sum, err := f.checksum(name)
	if err != nil {
		return noCLI(c, "CLI build "+name)
	}
	c.Set("X-Checksum-Sha256", sum)
	c.Set(fiber.HeaderContentType, "application/octet-stream")
	download := "docktrine"
	if strings.HasSuffix(name, ".exe") {
		download = "docktrine.exe"
	}
	c.Set(fiber.HeaderContentDisposition, `attachment; filename="`+download+`"`)
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return c.SendFile(filepath.Join(f.dir, name))
}

// Checksums lists the SHA-256 of every CLI binary, in sha256sum's format.
func (f *CLIFiles) Checksums(c *fiber.Ctx) error {
	var b strings.Builder
	for _, name := range cliFiles {
		sum, err := f.checksum(name)
		if err != nil {
			continue
		}
		fmt.Fprintf(&b, "%s  %s\n", sum, name)
	}
	if b.Len() == 0 {
		return noCLI(c, "CLI builds")
	}
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-cache")
	return c.SendString(b.String())
}

// installBase is the server address to fill into an install script:
// DOCKTRINE_URL, else the address the request came to, else "" (the script
// then asks for it).
func installBase(c *fiber.Ctx) string {
	base := PublicURL()
	if !ValidPublicURL(base) {
		base = strings.TrimRight(c.BaseURL(), "/")
	}
	if !ValidPublicURL(base) {
		return ""
	}
	return base
}

// InstallScript serves install-cli.sh with this server's address filled
// in. It always answers with a script, since whatever it sends is piped
// into sh.
func (f *CLIFiles) InstallScript(c *fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, "text/x-shellscript; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.SendString(strings.Replace(scripts.InstallCLI, `DOCKTRINE_URL=""`, `DOCKTRINE_URL=`+shellQuote(installBase(c)), 1))
}

// InstallPowerShell serves install-cli.ps1, the Windows installer, with
// this server's address filled in: `irm <url>/cli.ps1 | iex`.
func (f *CLIFiles) InstallPowerShell(c *fiber.Ctx) error {
	c.Set(fiber.HeaderContentType, "text/plain; charset=utf-8")
	c.Set(fiber.HeaderCacheControl, "no-store")
	return c.SendString(strings.Replace(scripts.InstallCLIWindows, `$DocktrineUrl = ""`, `$DocktrineUrl = `+psQuote(installBase(c)), 1))
}

// psQuote quotes s for PowerShell: inside single quotes nothing expands,
// and a quote is written twice.
func psQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}

// GetVersion godoc
// @Summary Server version
// @Description The server's version, the commit it was built from and that commit's date, and the oldest CLI release that still works with it. Needs no API key.
// @Tags system
// @Produce json
// @Success 200 {object} interface{}
// @Router /version [get]
func GetVersion(c *fiber.Ctx) error {
	return c.JSON(fiber.Map{
		"version": version.Version,
		"commit":  version.Commit,
		"date":    version.Date,
		"min_cli": version.MinCLI,
	})
}
