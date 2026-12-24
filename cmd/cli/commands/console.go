package commands

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Zeptile/docktrine/internal/console"
	"github.com/fasthttp/websocket"
	"golang.org/x/term"
)

// openDatabaseConsole connects this terminal to psql in a database.
func openDatabaseConsole(name string) error {
	in, out := int(os.Stdin.Fd()), int(os.Stdout.Fd())
	if isMintty(os.Stdin) {
		return fmt.Errorf("this doesn't work in Git Bash's own window. Run: winpty docktrine db console %s", name)
	}
	if !term.IsTerminal(in) || !term.IsTerminal(out) {
		return errors.New("the console needs a terminal: its input and output can't be piped")
	}
	// Without the terminal's size: a request is approved for its exact
	// address, and the window may change meanwhile
	conn, err := dialSocket(databasePath(name) + "/console")
	if err != nil {
		return err
	}
	defer conn.Close()

	restoreOutput := enableEscapes(os.Stdout)
	defer restoreOutput()
	state, err := term.MakeRaw(in)
	if err != nil {
		return err
	}
	defer term.Restore(in, state)

	// Ctrl-C is a keystroke now, but others can still end this
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(stop)
	go func() {
		if _, ok := <-stop; ok {
			conn.Close()
		}
	}()

	return bridgeTerminal(conn, os.Stdin, os.Stdout, func() (int, int, error) { return term.GetSize(out) })
}

// dialSocket opens a WebSocket of the API, waiting for approval as
// makeRequest does.
func dialSocket(path string) (*websocket.Conn, error) {
	// http becomes ws, and https wss
	address := "ws" + strings.TrimPrefix(apiURL, "http") + path
	header := http.Header{"X-Api-Key": {apiKey}, "User-Agent": {userAgent()}}
	dialer := &websocket.Dialer{Proxy: http.ProxyFromEnvironment, HandshakeTimeout: 45 * time.Second, Subprotocols: []string{"docktrine"}}
	dial := func() (*websocket.Conn, *http.Response, error) {
		conn, resp, err := dialer.Dial(address, header)
		if resp == nil {
			return nil, nil, unreachableError(baseURL, err)
		}
		if verr := checkServerVersion(resp); verr != nil {
			if conn != nil {
				conn.Close()
			}
			return nil, nil, verr
		}
		return conn, resp, err
	}
	conn, resp, err := dial()
	if err != nil && resp != nil {
		approved, aerr := waitForApproval(resp)
		if aerr != nil {
			return nil, aerr
		}
		if approved {
			conn, resp, err = dial()
		}
	}
	if err == nil {
		return conn, nil
	}
	if resp != nil {
		if herr := handleError(resp); herr != nil {
			return nil, herr
		}
	}
	return nil, err
}

// The server pings every 30 seconds
const socketSilence = 100 * time.Second

// How often to look whether the window changed size. Windows has no signal
// for it, so this is how it goes everywhere
var sizePoll = 500 * time.Millisecond

// bridgeTerminal passes keystrokes and output on until the session ends.
func bridgeTerminal(conn *websocket.Conn, in io.Reader, out io.Writer, size func() (int, int, error)) error {
	// One writer at a time
	var mu sync.Mutex
	write := func(kind int, data []byte) error {
		mu.Lock()
		defer mu.Unlock()
		return conn.WriteMessage(kind, data)
	}

	alive := func() { conn.SetReadDeadline(time.Now().Add(socketSilence)) }
	alive()
	conn.SetPingHandler(func(data string) error {
		alive()
		conn.WriteControl(websocket.PongMessage, []byte(data), time.Now().Add(10*time.Second))
		return nil
	})

	done := make(chan struct{})
	defer close(done)
	go func() {
		ticker := time.NewTicker(sizePoll)
		defer ticker.Stop()
		cols, rows := 0, 0
		for {
			if c, r, err := size(); err == nil && c > 0 && r > 0 && (c != cols || r != rows) {
				cols, rows = c, r
				data, _ := json.Marshal(console.Message{Type: console.TypeResize, Cols: min(c, console.MaxCols), Rows: min(r, console.MaxRows)})
				if write(websocket.TextMessage, data) != nil {
					return
				}
			}
			select {
			case <-done:
				return
			case <-ticker.C:
			}
		}
	}()
	// Only once psql is there: the terminal echoes what comes earlier, and
	// the server can't tell then where psql starts
	typing := sync.OnceFunc(func() { go passInput(in, write) })

	for {
		kind, data, err := conn.ReadMessage()
		if err != nil {
			return errors.New("the connection to the server was lost")
		}
		alive()
		typing()
		if kind == websocket.BinaryMessage {
			if _, err := out.Write(data); err != nil {
				return err
			}
			continue
		}
		var m console.Message
		if json.Unmarshal(data, &m) != nil {
			continue
		}
		switch m.Type {
		case console.TypeExit:
			if m.Code != nil && *m.Code != 0 {
				return fmt.Errorf("psql ended with exit code %d", *m.Code)
			}
			return nil
		case console.TypeClosed:
			return errors.New(m.Reason)
		case console.TypeError:
			return errors.New(m.Message)
		}
	}
}

// passInput sends what is typed until either side ends.
func passInput(in io.Reader, write func(kind int, data []byte) error) {
	buf := make([]byte, 4096)
	for {
		n, err := in.Read(buf)
		if n > 0 && write(websocket.BinaryMessage, buf[:n]) != nil || err != nil {
			return
		}
	}
}
