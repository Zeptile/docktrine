package main

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/wgnet/userspace"
)

// netDial is `docktrine-api net-dial [--socket path] <host> <port>`.
func netDial(args []string) {
	fs := flag.NewFlagSet("net-dial", flag.ExitOnError)
	socket := fs.String("socket", "", "Docktrine's network socket (default: <data>/ssh/"+userspace.SocketName+")")
	fs.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: docktrine-api net-dial [--socket path] <host> <port>")
		fmt.Fprintln(os.Stderr, "Joins stdin and stdout to host:port on the WireGuard network, through Docktrine's userspace stack (ssh's ProxyCommand).")
	}
	fs.Parse(args)
	if fs.NArg() != 2 {
		fs.Usage()
		os.Exit(2)
	}
	if *socket == "" {
		*socket = userspace.SocketPath(database.DataPath())
	}
	if err := userspace.NetDial(*socket, fs.Arg(0), fs.Arg(1), os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "docktrine net-dial:", err)
		os.Exit(1)
	}
}

// netDialCommand is the ProxyCommand ssh runs for nodes on the network.
func netDialCommand(socket string) (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "", err
	}
	abs, err := filepath.Abs(socket)
	if err != nil {
		return "", err
	}
	// ssh runs it with the shell; %h and %p are its own
	return quote(exe) + " net-dial --socket " + quote(abs) + " %h %p", nil
}

func quote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}
