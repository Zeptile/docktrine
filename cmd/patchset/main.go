// Command patchset builds, signs and checks the virtual patch sets the
// patches workflow publishes (docs/releasing.md):
//
//	patchset build -dir lb/patches -version 2026-12-19 -o dist/patches.json
//	PATCHES_SIGNING_KEY=... patchset sign dist/patches.json   # writes .sig
//	patchset verify dist/patches.json dist/patches.json.sig
//	patchset next-version 2026-12-19 [existing tags...]
//	patchset keygen                                           # a new key
//	patchset promote LIST.json RECORD.json [LP-0001]          # promote.go
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"os"
	"strings"

	"github.com/Zeptile/docktrine/lb/patches"
)

func main() {
	if len(os.Args) < 2 {
		usage()
	}
	var err error
	switch os.Args[1] {
	case "build":
		err = build(os.Args[2:])
	case "sign":
		err = sign(os.Args[2:])
	case "verify":
		err = verify(os.Args[2:])
	case "next-version":
		err = nextVersion(os.Args[2:])
	case "keygen":
		err = keygen()
	case "promote":
		err = promote(os.Args[2:])
	default:
		usage()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "patchset:", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprintln(os.Stderr, "usage: patchset build|sign|verify|next-version|keygen|promote")
	os.Exit(2)
}

func build(args []string) error {
	fs := flag.NewFlagSet("build", flag.ExitOnError)
	dir := fs.String("dir", "lb/patches", "the patches' directory")
	version := fs.String("version", "", "the set's version (2026-12-19)")
	out := fs.String("o", patches.SetFile, "where to write the set")
	_ = fs.Parse(args)
	s, err := patches.Build(os.DirFS(*dir), *version)
	if err != nil {
		return err
	}
	if s.Version == patches.BundledVersion {
		return errors.New("-version must be a date")
	}
	b, err := s.Marshal()
	if err != nil {
		return err
	}
	fmt.Printf("%s: %d patches\n", s.Version, len(s.Patches))
	return os.WriteFile(*out, b, 0o644)
}

// sign reads the key from PATCHES_SIGNING_KEY, never from an argument.
func sign(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: patchset sign <set>")
	}
	key, err := patches.KeyFromSeed(strings.TrimSpace(os.Getenv("PATCHES_SIGNING_KEY")))
	if err != nil {
		return fmt.Errorf("PATCHES_SIGNING_KEY: %w", err)
	}
	if !trusted(key.Public().(ed25519.PublicKey)) {
		return errors.New("PATCHES_SIGNING_KEY isn't one of lb/patches/keys.go's: installs would refuse the set")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	return os.WriteFile(args[0]+".sig", patches.Sign(data, key), 0o644)
}

func trusted(pub ed25519.PublicKey) bool {
	for _, k := range patches.TrustedKeys() {
		if k.Equal(pub) {
			return true
		}
	}
	return false
}

func verify(args []string) error {
	if len(args) != 2 {
		return errors.New("usage: patchset verify <set> <sig>")
	}
	data, err := os.ReadFile(args[0])
	if err != nil {
		return err
	}
	sig, err := os.ReadFile(args[1])
	if err != nil {
		return err
	}
	s, err := patches.Verify(data, sig, patches.TrustedKeys())
	if err != nil {
		return err
	}
	fmt.Printf("%s: %d patches, signature good\n", s.Version, len(s.Patches))
	return nil
}

// nextVersion prints the version for a set published on date, after the
// patches-* tags already there: the date, then date.2, date.3...
func nextVersion(args []string) error {
	if len(args) < 1 {
		return errors.New("usage: patchset next-version <date> [tags...]")
	}
	date := args[0]
	taken := map[string]bool{}
	for _, t := range args[1:] {
		taken[strings.TrimPrefix(t, "patches-")] = true
	}
	v := date
	for n := 2; taken[v]; n++ {
		v = fmt.Sprintf("%s.%d", date, n)
	}
	if _, ok := patches.CompareVersions(v, v); !ok {
		return fmt.Errorf("%q isn't a date", date)
	}
	fmt.Println(v)
	return nil
}

func keygen() error {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	fmt.Println("public (lb/patches/keys.go):     ", base64.StdEncoding.EncodeToString(pub))
	fmt.Println("private (PATCHES_SIGNING_KEY):   ", base64.StdEncoding.EncodeToString(priv.Seed()))
	return nil
}
