package totp

import (
	"net/url"
	"testing"
	"time"
)

// RFC 6238 appendix B, SHA-1, cut to 6 digits
func TestRFCVectors(t *testing.T) {
	secret := encoding.EncodeToString([]byte("12345678901234567890"))
	for at, want := range map[int64]string{
		59: "287082", 1111111109: "081804", 1111111111: "050471",
		1234567890: "005924", 2000000000: "279037", 20000000000: "353130",
	} {
		if got, err := Code(secret, Step(time.Unix(at, 0))); err != nil || got != want {
			t.Errorf("at %d: %s %v, want %s", at, got, err, want)
		}
	}
}

func TestMatchAllowsOnePeriodOff(t *testing.T) {
	secret, err := NewSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_800_000_000, 0)
	for off, want := range map[int64]bool{-2: false, -1: true, 0: true, 1: true, 2: false} {
		code, _ := Code(secret, Step(now)+off)
		step, ok, err := Match(secret, code, now)
		if err != nil || ok != want || ok && step != Step(now)+off {
			t.Errorf("%d periods off: %d %v %v", off, step, ok, err)
		}
	}
	for _, code := range []string{"", "12345", "1234567", "abcdef"} {
		if _, ok, _ := Match(secret, code, now); ok {
			t.Errorf("%q was accepted", code)
		}
	}
	if _, _, err := Match("not base32!", "123456", now); err == nil {
		t.Error("a broken secret gave no error")
	}
}

func TestURI(t *testing.T) {
	u, err := url.Parse(URI("Docktrine", "alex@docktrine.example.com", "ABC"))
	if err != nil || u.Scheme != "otpauth" || u.Host != "totp" || u.Path != "/Docktrine:alex@docktrine.example.com" ||
		u.Query().Get("secret") != "ABC" || u.Query().Get("issuer") != "Docktrine" {
		t.Errorf("%v %v", u, err)
	}
}
