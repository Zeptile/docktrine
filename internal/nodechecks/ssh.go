package nodechecks

import (
	"path"
	"slices"
	"strings"
)

// SSHFiles is OpenSSH's server settings as they are on a machine.
type SSHFiles struct {
	// By path: sshd_config and what's in sshd_config.d
	Files map[string]string
	// Files there that couldn't be read
	Unread []string
}

const (
	sshConfig = "/etc/ssh/sshd_config"
	sshDir    = "/etc/ssh"
)

type sshAnswer int

const (
	sshUnknown sshAnswer = iota
	sshNoPasswords
	sshPasswords
	// Only for the users or addresses of a Match block
	sshSomePasswords
)

type sshSettings struct {
	files SSHFiles
	// The first value counts
	values map[string]string
	// A file that wasn't read came before the value
	unsure map[string]bool
	// Something in a Match block lets passwords in, or may
	matched, matchUnsure bool
}

var sshKeys = []string{"passwordauthentication", "kbdinteractiveauthentication", "usepam", "authenticationmethods"}

// passwords says whether the server lets anyone in with only a password.
func (f SSHFiles) passwords() sshAnswer {
	if _, ok := f.Files[sshConfig]; !ok {
		return sshUnknown
	}
	s := &sshSettings{files: f, unsure: map[string]bool{}, values: map[string]string{}}
	s.read(sshConfig, false, 0)
	value := func(key, otherwise string) (yes, sure bool) {
		v, ok := s.values[key]
		if !ok {
			v = otherwise
		}
		return strings.EqualFold(v, "yes"), !s.unsure[key]
	}
	password, passwordSure := value("passwordauthentication", "yes")
	keyboard, keyboardSure := value("kbdinteractiveauthentication", "yes")
	pam, pamSure := value("usepam", "no")
	// Other ways than a password come first, or go with it
	needsMore := !passwordEnough(s.values["authenticationmethods"])
	switch {
	case s.unsure["authenticationmethods"]:
		return sshUnknown
	case needsMore:
	case password && passwordSure, keyboard && keyboardSure && pam && pamSure:
		return sshPasswords
	case !passwordSure, !keyboardSure && (pam || !pamSure), !pamSure && keyboard:
		return sshUnknown
	}
	if s.matched {
		return sshSomePasswords
	}
	if s.matchUnsure {
		return sshUnknown
	}
	return sshNoPasswords
}

// passwordEnough says whether AuthenticationMethods lets a password in by
// itself.
func passwordEnough(methods string) bool {
	if methods == "" || strings.EqualFold(methods, "any") {
		return true
	}
	return slices.ContainsFunc(strings.Fields(methods), func(list string) bool {
		return !slices.ContainsFunc(strings.Split(list, ","), func(m string) bool {
			return !strings.HasPrefix(m, "password") && !strings.HasPrefix(m, "keyboard-interactive") && m != "none"
		})
	})
}

func (s *sshSettings) read(file string, inMatch bool, depth int) {
	for _, line := range strings.Split(s.files.Files[file], "\n") {
		key, value := sshLine(line)
		switch key {
		case "":
		case "match":
			inMatch = !strings.EqualFold(value, "all")
		case "include":
			for _, pattern := range strings.Fields(value) {
				s.include(strings.Trim(pattern, `"`), inMatch, depth)
			}
		case "challengeresponseauthentication", "skeyauthentication":
			s.set("kbdinteractiveauthentication", value, inMatch)
		default:
			if slices.Contains(sshKeys, key) {
				s.set(key, value, inMatch)
			}
		}
	}
}

func (s *sshSettings) set(key, value string, inMatch bool) {
	if inMatch {
		s.matched = s.matched || key != "usepam" && key != "authenticationmethods" && strings.EqualFold(value, "yes") ||
			key == "authenticationmethods" && passwordEnough(value)
		return
	}
	if _, ok := s.values[key]; !ok {
		s.values[key] = value
	}
}

func (s *sshSettings) include(pattern string, inMatch bool, depth int) {
	if !path.IsAbs(pattern) {
		pattern = path.Join(sshDir, pattern)
	}
	matches := func(file string) bool { ok, _ := path.Match(pattern, file); return ok }
	found := []string{}
	for file := range s.files.Files {
		if matches(file) {
			found = append(found, file)
		}
	}
	slices.Sort(found)
	// Only the encryption is in there, and what's outside sshd_config.d
	// isn't read
	unread := !strings.HasPrefix(pattern, "/etc/crypto-policies/") &&
		(path.Dir(pattern) != sshConfig+".d" && len(found) == 0 || slices.ContainsFunc(s.files.Unread, matches) || depth > 8)
	if unread {
		if inMatch {
			s.matchUnsure = true
		} else {
			// It can have a Match block too
			s.matchUnsure = true
			for _, key := range sshKeys {
				if _, ok := s.values[key]; !ok {
					s.unsure[key] = true
				}
			}
		}
	}
	if depth > 8 {
		return
	}
	for _, file := range found {
		// A Match block ends with its file
		s.read(file, inMatch, depth+1)
	}
}

// sshLine splits a line of settings; the key is in lower case.
func sshLine(line string) (key, value string) {
	line = strings.TrimSpace(line)
	if line == "" || line[0] == '#' {
		return "", ""
	}
	i := strings.IndexAny(line, " \t=")
	if i < 0 {
		return strings.ToLower(line), ""
	}
	value = strings.TrimLeft(line[i:], " \t=")
	if j := strings.Index(value, " #"); j >= 0 {
		value = value[:j]
	}
	value = strings.TrimSpace(value)
	if len(value) > 1 && value[0] == '"' && strings.Count(value, `"`) == 2 && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	return strings.ToLower(line[:i]), value
}
