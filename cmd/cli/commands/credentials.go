package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

// savedLogin is an API key and the only server it's sent to.
type savedLogin struct {
	URL string `json:"url"`
	Key string `json:"key"`
	// Who the key acts as, for `docktrine servers`
	Account string `json:"account,omitempty"`
}

// savedLogins is the login file: one login per server, and the one that's
// used when nothing else names a server.
type savedLogins struct {
	Current string       `json:"current,omitempty"`
	Servers []savedLogin `json:"servers"`
}

func loginPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", fmt.Errorf("no place to save a login: %w", err)
	}
	return filepath.Join(dir, "docktrine", "login.json"), nil
}

// loadLogins reads the login file. No file, or no home directory to have one
// in, is no logins.
func loadLogins() (*savedLogins, error) {
	l := &savedLogins{}
	path, err := loginPath()
	if err != nil {
		return l, nil
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return l, nil
	}
	if err != nil {
		return nil, fmt.Errorf("couldn't read your saved login: %w", err)
	}
	// The file holds keys: close it again if something opened it up
	if info, err := os.Stat(path); err == nil && runtime.GOOS != "windows" && info.Mode().Perm()&0o077 != 0 {
		if os.Chmod(path, 0o600) == nil {
			fmt.Fprintf(os.Stderr, "warning: other users could read %s, which holds your API keys. It's private again.\n", path)
		}
	}
	if err := json.Unmarshal(data, l); err != nil {
		return nil, fmt.Errorf("your saved login in %s is damaged (%v). Delete the file and run \"docktrine login\"", path, err)
	}
	return l, nil
}

// save replaces the login file in one go, readable only by its owner.
func (l *savedLogins) save() error {
	path, err := loginPath()
	if err != nil {
		return err
	}
	if len(l.Servers) == 0 {
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(l, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("couldn't save the login: %w", err)
	}
	// CreateTemp makes files only their owner can read
	tmp, err := os.CreateTemp(dir, ".login-*")
	if err != nil {
		return fmt.Errorf("couldn't save the login: %w", err)
	}
	defer os.Remove(tmp.Name()) // a no-op once renamed
	_, err = tmp.Write(append(data, '\n'))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		return fmt.Errorf("couldn't save the login: %w", err)
	}
	return nil
}

// forServer is the login saved for exactly this server, or nil.
func (l *savedLogins) forServer(address string) *savedLogin {
	want, err := serverAddress(address)
	if err != nil {
		return nil
	}
	for i := range l.Servers {
		if have, err := serverAddress(l.Servers[i].URL); err == nil && have == want {
			return &l.Servers[i]
		}
	}
	return nil
}

// find is the login a user means by an address or just a hostname.
func (l *savedLogins) find(ref string) (*savedLogin, error) {
	if strings.Contains(ref, "://") {
		if s := l.forServer(ref); s != nil {
			return s, nil
		}
		return nil, fmt.Errorf("no saved login for %s (see \"docktrine servers\")", ref)
	}
	var found *savedLogin
	for i := range l.Servers {
		u, err := url.Parse(l.Servers[i].URL)
		if err != nil || (!strings.EqualFold(u.Host+u.Path, strings.TrimRight(ref, "/")) && !strings.EqualFold(u.Hostname(), ref)) {
			continue
		}
		if found != nil {
			return nil, fmt.Errorf("%s matches both %s and %s: give the whole address", ref, found.URL, l.Servers[i].URL)
		}
		found = &l.Servers[i]
	}
	if found == nil {
		return nil, fmt.Errorf("no saved login for %s (see \"docktrine servers\")", ref)
	}
	return found, nil
}

func (l *savedLogins) put(s savedLogin) {
	if old := l.forServer(s.URL); old != nil {
		*old = s
	} else {
		l.Servers = append(l.Servers, s)
	}
	l.Current = s.URL
}

func (l *savedLogins) remove(address string) {
	kept := []savedLogin{}
	for _, s := range l.Servers {
		if s.URL != address {
			kept = append(kept, s)
		}
	}
	l.Servers = kept
	// No other login takes its place: the next deploy must not quietly go
	// to another server
	if l.Current == address {
		l.Current = ""
	}
}

// serverAddress puts a server's address in one form, so two spellings of it
// compare equal: lower case, no default port, and no trailing slash. What's
// after ? or # goes, so an address copied from the browser works.
func serverAddress(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		scheme := "https://"
		if host, _, _ := strings.Cut(raw, "/"); isLoopback(host) {
			scheme = "http://"
		}
		raw = scheme + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return "", fmt.Errorf("that isn't a server's address: it looks like https://docktrine.example.com")
	}
	if u.User != nil {
		return "", fmt.Errorf("leave the username and password out of the server's address")
	}
	host := strings.ToLower(u.Host)
	if p := u.Port(); p == "" || (u.Scheme == "http" && p == "80") || (u.Scheme == "https" && p == "443") {
		host = strings.TrimSuffix(strings.TrimSuffix(host, p), ":")
	}
	return u.Scheme + "://" + host + strings.TrimRight(u.EscapedPath(), "/"), nil
}

func isLoopback(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.Trim(host, "[]")
	ip := net.ParseIP(host)
	return strings.EqualFold(host, "localhost") || (ip != nil && ip.IsLoopback())
}

// Where a setting came from, as whoami says it.
const (
	fromURLFlag = "--api-url"
	fromKeyFlag = "--api-key"
	fromURLEnv  = "DOCKTRINE_API_URL"
	fromKeyEnv  = "DOCKTRINE_API_KEY"
	fromSaved   = "saved login"
)

var urlSource, keySource string

// resolveConnection settles which server and key to use: flags, then the
// environment, then the saved login. The saved key is only used for the
// server it was saved for.
func resolveConnection(urlFlag, keyFlag bool) error {
	urlSource, keySource = "", ""
	if urlFlag {
		urlSource = fromURLFlag
	} else if v := os.Getenv(fromURLEnv); v != "" {
		apiURL, urlSource = v, fromURLEnv
	}
	if keyFlag {
		keySource = fromKeyFlag
	} else if v := os.Getenv(fromKeyEnv); v != "" {
		apiKey, keySource = v, fromKeyEnv
	}

	var loadErr error
	if urlSource == "" || keySource == "" {
		var logins *savedLogins
		if logins, loadErr = loadLogins(); loadErr == nil {
			if urlSource == "" && logins.Current != "" {
				apiURL, urlSource = logins.Current, fromSaved
			}
			if keySource == "" {
				if s := logins.forServer(apiURL); s != nil {
					apiKey, keySource = s.Key, fromSaved
				}
			}
		}
	}

	baseURL = strings.TrimRight(apiURL, "/")
	if baseURL != "" {
		apiURL = baseURL + "/api"
	}
	return loadErr
}

// requireConnection says what to do when there's no server or key.
func requireConnection() error {
	if baseURL != "" && apiKey != "" {
		return nil
	}
	if urlSource == fromURLFlag && baseURL == "" {
		return fmt.Errorf("--api-url is empty")
	}
	if keySource == fromKeyFlag && apiKey == "" {
		return fmt.Errorf("--api-key is empty")
	}
	logins, err := loadLogins()
	if err != nil {
		return err
	}
	if baseURL == "" {
		if len(logins.Servers) > 0 {
			return fmt.Errorf("no server is selected. Pick one of your logins with \"docktrine servers use <server>\" (\"docktrine servers\" lists them)")
		}
		return fmt.Errorf("not logged in. Run \"docktrine login https://docktrine.example.com\", with your server's address")
	}
	msg := fmt.Sprintf("not logged in to %s", baseURL)
	if urlSource != fromSaved {
		msg += fmt.Sprintf(" (the server in %s)", urlSource)
	}
	msg += fmt.Sprintf(". Run \"docktrine login %s\"", baseURL)
	if logins.Current != "" {
		msg += fmt.Sprintf(".\nYour saved login is for %s, and its key is only sent there", logins.Current)
	}
	return errors.New(msg)
}

// refusedError explains a 401: which key it was, and how to replace it.
func refusedError(reason string) error {
	msg := fmt.Sprintf("%s refused the API key", baseURL)
	if reason != "" {
		msg += " (" + reason + ")"
	}
	msg += ".\n"
	if reason == "" || reason == "Invalid API key" {
		msg = strings.TrimSuffix(msg, "\n") + " It may have been revoked.\n"
	}
	switch keySource {
	case fromKeyFlag, fromKeyEnv:
		// A login wouldn't help while this one wins
		return fmt.Errorf("%sThe key comes from %s, which is used before a saved login: leave it out and run \"docktrine login %s\"", msg, keySource, baseURL)
	default:
		return fmt.Errorf("%sCreate a new one at %s and run \"docktrine login %s\"", msg, accountPage(baseURL), baseURL)
	}
}

func accountPage(base string) string { return base + "/#/account" }

// unreachableError explains a request that got no answer.
func unreachableError(base string, err error) error {
	var redirect *redirectError
	if errors.As(err, &redirect) {
		return redirect
	}
	// url.Error repeats the method and the whole URL
	var ue *url.Error
	if errors.As(err, &ue) {
		err = ue.Err
	}
	return fmt.Errorf("couldn't reach %s: %w.\nCheck that the server is up and the address is right; \"docktrine login <address>\" changes it", base, err)
}

// redirectError stops a redirect that would take a saved key elsewhere.
type redirectError struct{ from, to string }

func (e *redirectError) Error() string {
	return fmt.Sprintf("%s redirects to %s, and the key saved for one isn't sent to the other. If the server moved, run \"docktrine login %s\"", e.from, e.to, e.to)
}

func origin(u *url.URL) string {
	a, err := serverAddress(u.Scheme + "://" + u.Host)
	if err != nil {
		return u.Scheme + "://" + u.Host
	}
	return a
}

// apiClient makes the requests that carry the key. Go drops Authorization
// when a redirect leaves the host, but not our X-API-Key.
var apiClient = &http.Client{
	CheckRedirect: func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 {
			return errors.New("stopped after 10 redirects")
		}
		if from, to := origin(via[0].URL), origin(req.URL); keySource == fromSaved && from != to {
			return &redirectError{from, to}
		}
		return nil
	},
}
