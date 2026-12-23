package main

import (
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
)

const createKeyUsage = "usage: docktrine-api create-key <name> [--owner <username>] [--unattended]"

// createKey is "docktrine-api create-key": it prints a new API key, alone
// on out, and returns the exit code. Once there are users the key needs one
// as its owner, who approves its sensitive actions unless it's unattended.
func createKey(db *database.DB, args []string, out, errOut io.Writer) int {
	var names []string
	owner, unattended := "", false
	for i := 0; i < len(args); i++ {
		value, inline := strings.CutPrefix(args[i], "--owner=")
		switch {
		case inline:
			owner = value
		case args[i] == "--owner" && i+1 < len(args):
			i++
			owner = args[i]
		case args[i] == "--unattended":
			unattended = true
		case strings.HasPrefix(args[i], "-"):
			fmt.Fprintln(errOut, createKeyUsage)
			return 2
		default:
			names = append(names, args[i])
		}
	}
	if len(names) != 1 {
		fmt.Fprintln(errOut, createKeyUsage)
		return 2
	}

	key, err := db.CreateKeyOnServer(names[0], owner, unattended)
	if errors.Is(err, database.ErrKeyOwnerNeeded) {
		fmt.Fprintf(errOut, "error: %s: add --owner <username>.\n", err)
		if users, err := db.ListUsers(); err == nil {
			list := []string{}
			for _, u := range users {
				if u.SuspendedAt == nil {
					list = append(list, u.Username)
				}
			}
			fmt.Fprintf(errOut, "Users: %s\n", strings.Join(list, ", "))
		}
		fmt.Fprintln(errOut, "The key can do what its owner can. To make someone an admin: docktrine-api invite <username>")
		return 2
	}
	if err != nil {
		fmt.Fprintln(errOut, "error:", err)
		return 1
	}
	detail := map[string]any{}
	whose, until := "", ""
	if key.Owner != "" {
		whose = " for " + key.Owner
		detail["owner"] = key.Owner
		detail["unattended"] = key.Unattended
	}
	if key.ExpiresAt != nil {
		until = ", until " + key.ExpiresAt.UTC().Format("2006-01-02")
	}
	if err := db.RecordAudit(&database.AuditEvent{
		Actor: "command line", Via: "system", Action: "key.create",
		Target: "key:" + key.Name, Outcome: database.AuditOK, Detail: detail,
	}); err != nil {
		fmt.Fprintln(errOut, "warning: not in the audit log:", err)
	}
	fmt.Fprintf(errOut, "Created API key %q%s%s. Store it now, it won't be shown again:\n", key.Name, whose, until)
	fmt.Fprintln(out, key.Key)
	return 0
}
