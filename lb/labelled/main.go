// Command labelled makes the traffic that waf suggest is judged on, every
// visitor of it known to be ordinary or hostile, and keeps the events a
// gateway made of it. run.sh runs it all; see README.md.
//
//	labelled app [ADDR]               the small app behind the gateway
//	labelled send -tests DIR ...      everyone but the browser's visitors
//	labelled events -labels F ...     the events so far, labelled
//	labelled judge EVENTS...          what suggest would say of them
package main

import (
	"cmp"
	"fmt"
	"os"
	"strings"
)

func main() {
	if len(os.Args) < 2 {
		fail(fmt.Errorf("usage: labelled app|send|events|judge"))
	}
	var err error
	switch os.Args[1] {
	case "app":
		err = serveApp(cmp.Or(strings.Join(os.Args[2:], ""), ":8080"))
	case "send":
		err = send(os.Args[2:])
	case "events":
		err = collect(os.Args[2:])
	case "judge":
		err = judge(os.Args[2:])
	default:
		err = fmt.Errorf("no command %q", os.Args[1])
	}
	if err != nil {
		fail(err)
	}
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "labelled:", err)
	os.Exit(1)
}
