package commands

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strings"
	"text/tabwriter"

	"github.com/spf13/cobra"
	"golang.org/x/term"
)

// account is what GET /me says about a key.
type account struct {
	User *struct {
		Username    string `json:"username"`
		DisplayName string `json:"display_name"`
	} `json:"user"`
	Role    string `json:"role"`
	KeyName string `json:"key_name"`
	// Nil from a server that has none yet
	SecondFactor *struct {
		Enabled  bool `json:"enabled"`
		Required bool `json:"required"`
	} `json:"second_factor"`
}

func (a account) String() string {
	if a.User == nil {
		return "no account (a key without an owner)"
	}
	if a.User.DisplayName != "" && a.User.DisplayName != a.User.Username {
		return a.User.Username + " (" + a.User.DisplayName + ")"
	}
	return a.User.Username
}

// name is the account in a word, for the list of servers.
func (a account) name() string {
	if a.User == nil {
		return "key " + a.KeyName
	}
	return a.User.Username
}

// findServer checks that a Docktrine server answers at address, without
// sending it a key. It returns the address to save, which is the https one
// when the server sends http there.
func findServer(address string) (string, error) {
	client := &http.Client{
		Timeout: shortClient.Timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 10 {
				return errors.New("stopped after 10 redirects")
			}
			if !strings.EqualFold(req.URL.Hostname(), via[0].URL.Hostname()) {
				return &redirectError{origin(via[0].URL), origin(req.URL)}
			}
			return nil
		},
	}
	req, err := http.NewRequest("GET", address+"/api/version", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", userAgent())
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		var redirect *redirectError
		if errors.As(err, &redirect) {
			return "", fmt.Errorf("%s redirects to %s. If that's your server, run \"docktrine login %s\"", redirect.from, redirect.to, redirect.to)
		}
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return "", fmt.Errorf("couldn't reach %s: %w.\nCheck that the server is up and the address is right", address, err)
	}
	defer resp.Body.Close()
	var v serverVersion
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&v) != nil || v.Version == "" {
		return "", fmt.Errorf("%s answers, but not as a Docktrine server (HTTP %d). Use the address you open Docktrine at in a browser", address, resp.StatusCode)
	}
	final := *resp.Request.URL
	base, ok := strings.CutSuffix(final.Path, "/api/version")
	if !ok {
		return address, nil
	}
	return serverAddress(final.Scheme + "://" + final.Host + base)
}

// readSecret reads a line from the terminal without showing it. Ctrl-C has
// to turn the terminal's echo back on before leaving.
func readSecret(prompt string) (string, error) {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) {
		return readSecretMintty(prompt)
	}
	state, err := term.GetState(fd)
	if err != nil {
		return "", err
	}
	interrupted := make(chan os.Signal, 1)
	done := make(chan struct{})
	signal.Notify(interrupted, os.Interrupt)
	defer signal.Stop(interrupted)
	defer close(done)
	go func() {
		select {
		case <-interrupted:
			term.Restore(fd, state)
			fmt.Fprintln(os.Stderr)
			os.Exit(130)
		case <-done:
		}
	}()
	fmt.Fprint(os.Stderr, prompt)
	data, err := term.ReadPassword(fd)
	fmt.Fprintln(os.Stderr)
	return string(data), err
}

// stdinIsTerminal says whether there's someone to ask. Git Bash's window,
// mintty, isn't a Windows console: programs get a pipe there.
func stdinIsTerminal() bool {
	return term.IsTerminal(int(os.Stdin.Fd())) || isMintty(os.Stdin)
}

// readSecretMintty is readSecret in mintty, where only Git Bash's own stty
// can hide what's typed.
func readSecretMintty(prompt string) (string, error) {
	stty := func(args ...string) (string, error) {
		cmd := exec.Command("stty", args...)
		cmd.Stdin = os.Stdin
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	state, err := stty("-g")
	if err == nil {
		_, err = stty("-echo")
	}
	if err != nil {
		return "", fmt.Errorf("this terminal can't hide what you type (stty: %w). Pipe the key in with --key-stdin, or put winpty before the command", err)
	}
	restore := func() {
		stty(state)
		fmt.Fprintln(os.Stderr)
	}
	interrupted := make(chan os.Signal, 1)
	signal.Notify(interrupted, os.Interrupt)
	defer signal.Stop(interrupted)
	fmt.Fprint(os.Stderr, prompt)
	type line struct {
		text string
		err  error
	}
	read := make(chan line, 1)
	go func() {
		text, err := bufio.NewReader(os.Stdin).ReadString('\n')
		read <- line{text, err}
	}()
	select {
	case <-interrupted:
		restore()
		os.Exit(130)
		return "", nil
	case l := <-read:
		restore()
		return strings.TrimRight(l.text, "\r\n"), l.err
	}
}

// checkKey catches what can't be a key before it's sent anywhere.
func checkKey(key string) (string, error) {
	key = strings.TrimSpace(key)
	if key == "" {
		return "", fmt.Errorf("no API key given")
	}
	for _, r := range key {
		if r <= ' ' || r > '~' {
			return "", fmt.Errorf("that isn't an API key: it has spaces or other characters a key never has")
		}
	}
	return key, nil
}

func readKey(base string, fromStdin bool) (string, error) {
	if fromStdin {
		data, err := io.ReadAll(io.LimitReader(os.Stdin, 1<<16))
		if err != nil {
			return "", err
		}
		return checkKey(string(data))
	}
	if !stdinIsTerminal() {
		return "", fmt.Errorf("there's no terminal to ask for the key on. Pipe it in with --key-stdin")
	}
	fmt.Fprintf(os.Stderr, "Create an API key at %s\n", accountPage(base))
	key, err := readSecret("Paste it here (it won't show): ")
	if err != nil {
		return "", fmt.Errorf("couldn't read the key: %w", err)
	}
	return checkKey(key)
}

// loginAddress picks the server to log in to: the argument, --api-url, the
// environment, the current login, or what the user types.
func loginAddress(cmd *cobra.Command, args []string) (string, error) {
	given := ""
	if len(args) > 0 {
		given = args[0]
	} else if cmd.Flags().Changed("api-url") {
		given = apiURL
	} else if v := os.Getenv(fromURLEnv); v != "" {
		given = v
	} else if l, err := loadLogins(); err != nil {
		return "", err
	} else if l.Current != "" {
		given = l.Current
	} else if fromStdin, _ := cmd.Flags().GetBool("key-stdin"); !fromStdin && stdinIsTerminal() {
		fmt.Fprint(os.Stderr, "Your server's address (https://docktrine.example.com): ")
		line, err := bufio.NewReader(os.Stdin).ReadString('\n')
		if err != nil {
			fmt.Fprintln(os.Stderr)
			return "", fmt.Errorf("no address given")
		}
		given = line
	} else {
		return "", fmt.Errorf("which server? Run \"docktrine login https://docktrine.example.com\", with your server's address")
	}
	if strings.HasPrefix(given, "dkt_") {
		return "", fmt.Errorf("that's an API key, not an address. Your shell's history and other users can see it there: revoke it, and give a new one when \"docktrine login <address>\" asks")
	}
	return serverAddress(given)
}

func runLogin(cmd *cobra.Command, args []string) error {
	if cmd.Flags().Changed("api-key") {
		return fmt.Errorf("--api-key isn't used here: other users and your shell's history can see it. Leave it out to be asked for the key, or pipe it in with --key-stdin")
	}
	address, err := loginAddress(cmd, args)
	if err != nil {
		return err
	}
	logins, err := loadLogins()
	if err != nil {
		return err
	}
	if baseURL, err = findServer(address); err != nil {
		return err
	}
	if baseURL != address {
		fmt.Fprintf(os.Stderr, "%s sends you to %s: using that.\n", address, baseURL)
	}
	if u, err := url.Parse(baseURL); err == nil && u.Scheme == "http" && !isLoopback(u.Host) {
		fmt.Fprintf(os.Stderr, "warning: %s isn't encrypted, so the network in between can read your key. Use https if the server has it.\n", baseURL)
	}

	fromStdin, _ := cmd.Flags().GetBool("key-stdin")
	if apiKey, err = readKey(baseURL, fromStdin); err != nil {
		return err
	}
	// From here on it's treated as saved: it doesn't follow redirects
	apiURL, urlSource, keySource = baseURL+"/api", fromSaved, fromSaved
	var me account
	if err := apiJSON("GET", "/me", nil, &me); err != nil {
		return fmt.Errorf("%w.\nNothing was saved", err)
	}

	logins.put(savedLogin{URL: baseURL, Key: apiKey, Account: me.name()})
	if err := logins.save(); err != nil {
		return err
	}
	path, _ := loginPath()
	fmt.Printf("Logged in to %s as %s, with the key %s.\n", baseURL, me, me.KeyName)
	fmt.Printf("Saved in %s, readable only by you.\n", path)
	if len(logins.Servers) > 1 {
		fmt.Println("Commands now use this server. \"docktrine servers\" lists the others.")
	}
	warnOverrides()
	return nil
}

// warnOverrides says when the environment wins over the saved login, or the
// change just made would seem to do nothing.
func warnOverrides() {
	set := []string{}
	for _, name := range []string{fromURLEnv, fromKeyEnv} {
		if os.Getenv(name) != "" {
			set = append(set, name)
		}
	}
	if len(set) > 0 {
		fmt.Fprintf(os.Stderr, "warning: %s set in this shell, and used before the saved login. Unset %s to use it.\n",
			strings.Join(set, " and ")+map[bool]string{true: " is", false: " are"}[len(set) == 1],
			map[bool]string{true: "it", false: "them"}[len(set) == 1])
	}
}

func runLogout(cmd *cobra.Command, args []string) error {
	logins, err := loadLogins()
	if err != nil {
		return err
	}
	all, _ := cmd.Flags().GetBool("all")
	var gone []savedLogin
	switch {
	case all && len(args) > 0:
		return fmt.Errorf("give a server or --all, not both")
	case len(logins.Servers) == 0:
		fmt.Println("You have no saved login.")
		warnOverrides()
		return nil
	case all:
		gone = append(gone, logins.Servers...)
	default:
		ref := logins.Current
		if len(args) > 0 {
			ref = args[0]
		} else if cmd.Flags().Changed("api-url") {
			ref = apiURL
		}
		if ref == "" {
			return fmt.Errorf("which server? \"docktrine servers\" lists your logins; --all removes them all")
		}
		s, err := logins.find(ref)
		if err != nil {
			return err
		}
		gone = append(gone, *s)
	}
	for _, s := range gone {
		logins.remove(s.URL)
	}
	if err := logins.save(); err != nil {
		return err
	}
	for _, s := range gone {
		fmt.Printf("Logged out of %s. The key still works until you revoke it at %s\n", s.URL, accountPage(s.URL))
		if u, err := url.Parse(s.URL); err == nil && dockerLoggedIn(u.Host) {
			fmt.Printf("Docker keeps its own login to the registry there: docker logout %s\n", u.Host)
		}
	}
	if logins.Current == "" && len(logins.Servers) > 0 {
		fmt.Println("No server is selected now: pick one with \"docktrine servers use <server>\".")
	}
	warnOverrides()
	return nil
}

func runWhoami(cmd *cobra.Command, args []string) error {
	var me account
	if err := apiJSON("GET", "/me", nil, &me); err != nil {
		return err
	}
	fmt.Printf("Server   %s (from %s)\n", baseURL, sourceName(urlSource))
	fmt.Printf("Account  %s\n", me)
	if me.Role != "" {
		fmt.Printf("Role     %s\n", me.Role)
	}
	if f := me.SecondFactor; f != nil {
		state := "off: a password is enough to sign in to the web UI"
		if f.Enabled {
			state = "on: signing in to the web UI takes a passkey or a code"
		} else if f.Required {
			state = "off, but required: you set one up at your next sign-in to the web UI"
		}
		fmt.Printf("2FA      %s\n", state)
	}
	fmt.Printf("Key      %s (from %s)\n", me.KeyName, sourceName(keySource))
	return nil
}

func sourceName(source string) string {
	if source == fromSaved {
		if path, err := loginPath(); err == nil {
			return "the login saved in " + path
		}
	}
	return source
}

func listServers(cmd *cobra.Command, args []string) error {
	logins, err := loadLogins()
	if err != nil {
		return err
	}
	if len(logins.Servers) == 0 {
		fmt.Println("You have no saved login. Run \"docktrine login https://docktrine.example.com\", with your server's address.")
		return nil
	}
	w := tabwriter.NewWriter(os.Stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(w, "\tSERVER\tACCOUNT")
	for _, s := range logins.Servers {
		mark := ""
		if s.URL == logins.Current {
			mark = "*"
		}
		fmt.Fprintf(w, "%s\t%s\t%s\n", mark, s.URL, s.Account)
	}
	w.Flush()
	if logins.Current == "" {
		fmt.Println("\nNone is selected: pick one with \"docktrine servers use <server>\".")
	}
	warnOverrides()
	return nil
}

func useServer(cmd *cobra.Command, args []string) error {
	logins, err := loadLogins()
	if err != nil {
		return err
	}
	s, err := logins.find(args[0])
	if err != nil {
		return err
	}
	logins.Current = s.URL
	if err := logins.save(); err != nil {
		return err
	}
	fmt.Printf("Commands now use %s, as %s.\n", s.URL, s.Account)
	warnOverrides()
	return nil
}

func init() {
	loginCmd := &cobra.Command{
		Use:   "login [url]",
		Short: "Log in to a Docktrine server, once",
		Long: `Asks for an API key (create one on your Account page), checks it with the
server and saves it in your config directory, readable only by you. Commands
then use that server. The key is only ever sent to the server it was saved
for.

Log in to several servers to switch between them with "docktrine servers".

In a script, pipe the key in:
  docktrine login https://docktrine.example.com --key-stdin < key.txt

--api-url, --api-key, DOCKTRINE_API_URL and DOCKTRINE_API_KEY are used before
the saved login.`,
		Args: cobra.MaximumNArgs(1),
		RunE: runLogin,
	}
	loginCmd.Flags().Bool("key-stdin", false, "Read the API key from standard input")

	logoutCmd := &cobra.Command{
		Use:   "logout [server]",
		Short: "Remove a saved login",
		Long: `Removes the current login from this machine, or the given server's. The key
itself keeps working until you revoke it on your Account page.`,
		Args: cobra.MaximumNArgs(1),
		RunE: runLogout,
	}
	logoutCmd.Flags().Bool("all", false, "Remove every saved login")

	whoamiCmd := &cobra.Command{
		Use:   "whoami",
		Short: "Show the server, the account and where the settings come from",
		Args:  cobra.NoArgs,
		RunE:  runWhoami,
	}

	serversCmd := &cobra.Command{
		Use:   "servers",
		Short: "List the Docktrine servers you're logged in to, or switch",
		Long: `Lists your saved logins; * marks the one commands use. These are Docktrine
servers: for the machines your apps run on, see "docktrine nodes".`,
		Args: cobra.NoArgs,
		RunE: listServers,
	}
	serversCmd.AddCommand(&cobra.Command{
		Use:   "use <server>",
		Short: "Make commands use another server you're logged in to",
		Long:  `The server is its address, or just its hostname.`,
		Args:  cobra.ExactArgs(1),
		RunE:  useServer,
	})
	rootCmd.AddCommand(loginCmd, logoutCmd, whoamiCmd, serversCmd)
}
