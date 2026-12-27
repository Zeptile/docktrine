package docktrine

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/caddyserver/caddy/v2"
	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
	crs "github.com/corazawaf/coraza-coreruleset/crs/v4"
	"github.com/corazawaf/coraza/v3"
	"github.com/corazawaf/coraza/v3/experimental"
	"github.com/corazawaf/coraza/v3/types"
)

func init() {
	caddy.RegisterModule(WAF{})
}

// WAF inspects a route's requests with Coraza and the OWASP Core Rule Set:
//
//	{"handler": "docktrine_waf", "route": "12", "mode": "detect",
//	 "paranoia": 1, "body_limit": 131072,
//	 "over_limit": {"uploads": "pass", "others": "refuse"},
//	 "exclusions": [{"rule": 942100, "path": "/search"}],
//	 "patches_off": ["VP-0001"]}
//
// Only requests are inspected: headers, then the body up to body_limit.
// Responses never are. What matches goes to the event ring (GET
// /docktrine/waf/events). In detect the request goes on unchanged; in block
// one the rules refuse is answered with their status (403) and one over the
// limit that over_limit refuses with 413.
//
// Every route with the same settings shares one compiled WAF: the route ID
// isn't part of it.
type WAF struct {
	// The route's ID in Docktrine, for events
	Route string `json:"route"`
	// off, detect or block
	Mode string `json:"mode"`
	// The Core Rule Set's paranoia level, 1 (default) to 4
	Paranoia int `json:"paranoia,omitempty"`
	// Bytes of a request body inspected (default 128 KiB)
	BodyLimit int64 `json:"body_limit,omitempty"`
	// What happens to a body over the limit
	OverLimit OverLimit `json:"over_limit,omitzero"`
	// Rules that don't apply, everywhere or under a path
	Exclusions []Exclusion `json:"exclusions,omitempty"`
	// Virtual patches (by ID, "VP-0001") the route doesn't run; an ID the
	// image doesn't have is ignored
	PatchesOff []string `json:"patches_off,omitempty"`

	waf     *sharedWAF
	key     string
	uploads []string
	// The virtual patches it runs: the config's set, or the image's
	set *patchSet
	// Where its events go: theEvents, but for a patch test's
	sink *events
	// Its route in theAnswered
	answered uint64
}

func (w *WAF) events() *events {
	if w.sink != nil {
		return w.sink
	}
	return theEvents
}

// Modes
const (
	ModeOff    = "off"
	ModeDetect = "detect"
	ModeBlock  = "block"
)

// What happens to a body over the limit
const (
	// Inspected up to the limit, the rest passed on unread
	OverPass = "pass"
	// 413 in block mode; logged in detect
	OverRefuse = "refuse"
)

// DefaultBodyLimit is Coraza's own default for bodies kept in memory.
const DefaultBodyLimit = 128 << 10

// MaxBodyLimit is the most Coraza takes (SecRequestBodyLimit's hard limit).
const MaxBodyLimit = 1 << 30

// DefaultUploadTypes are the content types of uploads: a file can be large
// and legitimate, so past the limit it passes on by default.
var DefaultUploadTypes = []string{"multipart/form-data", "application/octet-stream"}

// OverLimit says what happens to a request body over the limit, by kind:
// uploads (UploadTypes) and everything else (JSON, forms, XML...), which
// an attacker could pad past the limit to hide an exploit.
type OverLimit struct {
	// pass (default) or refuse
	Uploads string `json:"uploads,omitempty"`
	// refuse (default) or pass
	Others string `json:"others,omitempty"`
	// Media types counted as uploads (default DefaultUploadTypes)
	UploadTypes []string `json:"upload_types,omitempty"`
}

// Exclusion turns a rule off for the route, or only under a path prefix.
// With To it's every rule from Rule to To.
type Exclusion struct {
	Rule int    `json:"rule"`
	To   int    `json:"to,omitempty"`
	Path string `json:"path,omitempty"`
}

// CaddyModule returns the module's information.
func (WAF) CaddyModule() caddy.ModuleInfo {
	return caddy.ModuleInfo{
		ID:  "http.handlers.docktrine_waf",
		New: func() caddy.Module { return new(WAF) },
	}
}

// Validate checks the settings and fills in defaults.
func (w *WAF) Validate() error {
	switch w.Mode {
	case ModeOff, ModeDetect, ModeBlock:
	default:
		return fmt.Errorf("mode must be off, detect or block, not %q", w.Mode)
	}
	if w.Paranoia == 0 {
		w.Paranoia = 1
	}
	if w.Paranoia < 1 || w.Paranoia > 4 {
		return fmt.Errorf("paranoia must be 1 to 4, not %d", w.Paranoia)
	}
	if w.BodyLimit == 0 {
		w.BodyLimit = DefaultBodyLimit
	}
	if w.BodyLimit < 1 || w.BodyLimit > MaxBodyLimit {
		return fmt.Errorf("body_limit must be 1 byte to 1 GiB, not %d", w.BodyLimit)
	}
	if w.OverLimit.Uploads == "" {
		w.OverLimit.Uploads = OverPass
	}
	if w.OverLimit.Others == "" {
		w.OverLimit.Others = OverRefuse
	}
	for _, v := range []string{w.OverLimit.Uploads, w.OverLimit.Others} {
		if v != OverPass && v != OverRefuse {
			return fmt.Errorf("over_limit takes pass or refuse, not %q", v)
		}
	}
	w.uploads = DefaultUploadTypes
	if w.OverLimit.UploadTypes != nil {
		w.uploads = nil
		for _, t := range w.OverLimit.UploadTypes {
			t = strings.ToLower(strings.TrimSpace(t))
			if !validMediaType(t) {
				return fmt.Errorf("upload type %q isn't a media type", t)
			}
			w.uploads = append(w.uploads, t)
		}
	}
	for _, e := range w.Exclusions {
		if e.Rule < 1 {
			return fmt.Errorf("exclusion: rule must be a rule ID, not %d", e.Rule)
		}
		if e.To != 0 && e.To < e.Rule {
			return fmt.Errorf("exclusion of rules %d to %d: the range ends before it starts", e.Rule, e.To)
		}
		if e.Path != "" && !validPathPrefix(e.Path) {
			return fmt.Errorf("exclusion of rule %d: path %q must start with / and have no spaces, quotes or control characters", e.Rule, e.Path)
		}
	}
	for _, id := range w.PatchesOff {
		if !patchID.MatchString(id) {
			return fmt.Errorf("patches_off: %q isn't a patch ID (VP-0001)", id)
		}
	}
	w.PatchesOff = slices.Compact(slices.Sorted(slices.Values(w.PatchesOff)))
	return nil
}

// mediaType is a lowercase type/subtype with no parameters: safe to
// write into a rule.
var mediaType = regexp.MustCompile(`^[a-z0-9][a-z0-9!#$&^_.+-]*/[a-z0-9][a-z0-9!#$&^_.+-]*$`)

func validMediaType(t string) bool { return len(t) <= 128 && mediaType.MatchString(t) }

// validPathPrefix keeps a path safe to write into a rule.
func validPathPrefix(p string) bool {
	if !strings.HasPrefix(p, "/") || len(p) > 1024 {
		return false
	}
	for _, c := range p {
		if c <= ' ' || c == 0x7f || c == '"' || c == '\'' || c == '\\' {
			return false
		}
	}
	return true
}

// rules are what ctl:ruleRemoveById and SecRuleRemoveById take: an ID, or
// a range.
func (e Exclusion) rules() string {
	if e.To == 0 {
		return strconv.Itoa(e.Rule)
	}
	return fmt.Sprintf("%d-%d", e.Rule, e.To)
}

// Provision finds or builds the WAF for these settings.
func (w *WAF) Provision(ctx caddy.Context) error {
	if w.Route == "" {
		return fmt.Errorf("docktrine_waf: route is required")
	}
	if err := w.Validate(); err != nil {
		return fmt.Errorf("docktrine_waf: %w", err)
	}
	if w.Mode == ModeOff {
		return nil
	}
	w.answered = limitID("answered", w.Route)
	set, err := patchesFor(ctx)
	if err != nil {
		return fmt.Errorf("docktrine_waf: virtual patches: %w", err)
	}
	w.set = set
	w.key = w.wafKey()
	v, _, err := wafs.LoadOrNew(w.key, func() (caddy.Destructor, error) {
		return buildWAF(w.Directives())
	})
	if err != nil {
		return fmt.Errorf("docktrine_waf: %w", err)
	}
	w.waf = v.(*sharedWAF)
	return nil
}

// Cleanup lets the WAF go with the last route that uses it.
func (w *WAF) Cleanup() error {
	if w.waf == nil {
		return nil
	}
	_, err := wafs.Delete(w.key)
	return err
}

// wafs has one *sharedWAF per distinct setting, by wafKey. A new config is
// provisioned before the old one is cleaned up, so a setting in both keeps
// its WAF through a load.
var wafs = caddy.NewUsagePool()

// wafKey is what a WAF is built from: the rules' settings, not the route.
func (w *WAF) wafKey() string {
	var set string
	if w.set != nil {
		set = w.set.key
	}
	b, _ := json.Marshal([]any{w.Mode, w.Paranoia, w.BodyLimit, w.uploads, w.Exclusions, w.PatchesOff, set})
	return string(b)
}

// Directives are the rules a WAF with these settings is built from.
func (w *WAF) Directives() string {
	engine := "DetectionOnly"
	if w.Mode == ModeBlock {
		engine = "On"
	}
	var b strings.Builder
	// From Coraza's coraza.conf-recommended: body processors and the
	// checks that go with them. The handler decides what happens past
	// the body limit, so Coraza only ever inspects what's under it, in
	// memory. No response inspection, no audit log, nothing on disk.
	// SecRxPreFilter skips a regex when its input lacks the literals any
	// match needs: about half the CPU for text-heavy bodies. Coraza marks it
	// experimental, and checks it against CRS's own attack tests.
	fmt.Fprintf(&b, `SecRuleEngine %s
SecRxPreFilter On
SecRequestBodyAccess On
SecRequestBodyLimit %d
SecRequestBodyInMemoryLimit %d
SecRequestBodyLimitAction ProcessPartial
SecRequestBodyJsonDepthLimit 1024
SecArgumentsLimit 1000
SecResponseBodyAccess Off
SecAuditEngine Off
SecRule REQUEST_HEADERS:Content-Type "^[^a-z]*(?:application(?:/soap\+|/)|text/)xml" "id:200000,phase:1,t:none,t:lowercase,pass,nolog,ctl:requestBodyProcessor=XML"
SecRule REQUEST_HEADERS:Content-Type "^[^a-z]*application/json" "id:200001,phase:1,t:none,t:lowercase,pass,nolog,ctl:requestBodyProcessor=JSON"
SecRule REQUEST_HEADERS:Content-Type "^[^a-z]*application/[^\s;,]*[+]json" "id:200006,phase:1,t:none,t:lowercase,pass,nolog,ctl:requestBodyProcessor=JSON"
SecRule URI_PARSE_ERROR "@eq 1" "id:200009,phase:1,t:none,log,deny,status:400,msg:'URI failed to parse'"
SecRule ARGUMENTS_LIMIT_REACHED "@eq 1" "id:200004,phase:1,t:none,log,deny,status:400,msg:'Argument limit reached (GET/PATH args)'"
SecRule INBOUND_DATA_ERROR "@eq 1" "id:200099,phase:2,t:none,pass,nolog,skipAfter:END-BODY-CHECKS"
SecRule REQBODY_ERROR "!@eq 0" "id:200002,phase:2,t:none,log,deny,status:400,msg:'Failed to parse request body',severity:2"
SecRule MULTIPART_STRICT_ERROR "!@eq 0" "id:200003,phase:2,t:none,log,deny,status:400,msg:'Multipart request body failed strict validation'"
SecRule ARGUMENTS_LIMIT_REACHED "@eq 1" "id:200005,phase:2,t:none,log,deny,status:400,msg:'Argument limit reached (POST args)'"
SecMarker END-BODY-CHECKS
Include @crs-setup.conf.example
SecAction "id:900000,phase:1,pass,t:none,nolog,setvar:tx.blocking_paranoia_level=%d"
`, engine, w.BodyLimit, w.BodyLimit, w.Paranoia)
	// Upload types are allowed content types, and inspected as they are
	// (multipart has its own parser): CRS would read any other body as a
	// form, and a file's bytes look like attacks.
	allowed := "|application/x-www-form-urlencoded| |multipart/form-data| |text/xml| |application/xml| |application/soap+xml| |application/json|"
	for i, t := range w.uploads {
		if !strings.Contains(allowed, "|"+t+"|") {
			allowed += " |" + t + "|"
		}
		if t != "multipart/form-data" {
			fmt.Fprintf(&b, "SecRule REQUEST_HEADERS:Content-Type \"@rx ^%s(?:[\\s;]|$)\" \"id:%d,phase:1,pass,t:none,t:lowercase,nolog,ctl:requestBodyProcessor=RAW\"\n",
				regexp.QuoteMeta(t), uploadIDs+i)
		}
	}
	fmt.Fprintf(&b, "SecAction \"id:900220,phase:1,pass,t:none,nolog,setvar:'tx.allowed_request_content_type=%s'\"\n", allowed)
	// Under a path: turned off for the request before the rule set runs
	for i, e := range w.Exclusions {
		if e.Path != "" {
			fmt.Fprintf(&b, "SecRule REQUEST_FILENAME \"@beginsWith %s\" \"id:%d,phase:1,pass,t:none,nolog,ctl:ruleRemoveById=%s\"\n",
				e.Path, exclusionIDs+i, e.rules())
		}
	}
	// Virtual patches, before the rule set: a request one denies stops
	// there, and its events say so first
	b.WriteString(w.set.directives(w.PatchesOff))
	b.WriteString("Include @owasp_crs/*.conf\n")
	// Everywhere: removed from the WAF once it's loaded
	for _, e := range w.Exclusions {
		if e.Path == "" {
			fmt.Fprintf(&b, "SecRuleRemoveById %s\n", e.rules())
		}
	}
	return b.String()
}

// uploadIDs number the rules that set upload types' body processor.
const uploadIDs = 9000

// exclusionIDs is where the rules for path exclusions are numbered from,
// in the range ModSecurity leaves for local rules.
const exclusionIDs = 10000

// anomalyRules only add up other rules' scores: the 949 block evaluation
// (what blocks) and 980 correlation. Their matches aren't events; a
// request they'd block is marked so instead.
func anomalyRule(id int) bool {
	return (id >= 949000 && id < 950000) || (id >= 959000 && id < 960000) || (id >= 980000 && id < 981000)
}

// sharedWAF is one compiled WAF.
type sharedWAF struct {
	coraza.WAF
}

func buildWAF(directives string) (*sharedWAF, error) {
	waf, err := coraza.NewWAF(coraza.NewWAFConfig().
		WithRootFS(crs.FS).
		WithErrorCallback(onMatch).
		WithDirectives(directives))
	if err != nil {
		return nil, err
	}
	return &sharedWAF{waf}, nil
}

// Destruct implements caddy.Destructor.
func (s *sharedWAF) Destruct() error {
	if c, ok := s.WAF.(experimental.WAFCloser); ok {
		return c.Close()
	}
	return nil
}

// inspection is one request's: what onMatch has found so far.
type inspection struct {
	matches []Event
	// The WAF's virtual patches, which its rule IDs belong to
	set *patchSet
}

type inspectionKey struct{}

// onMatch is every WAF's error callback: Coraza calls it for each matched
// rule that logs. It finds the request's inspection through the
// transaction's context.
func onMatch(mr types.MatchedRule) {
	c, ok := mr.(interface{ Context() context.Context })
	if !ok || c.Context() == nil {
		return
	}
	in, ok := c.Context().Value(inspectionKey{}).(*inspection)
	if !ok {
		return
	}
	rule := mr.Rule()
	e := Event{RuleID: rule.ID(), Message: truncate(mr.Message(), maxMessage), Severity: rule.Severity().String()}
	if e.Severity == "unset" {
		e.Severity = ""
	}
	if p := in.set.forRule(e.RuleID); p != nil {
		e.Patch, e.CVE, e.patchDetect = p.ID, strings.Join(p.CVEs, ", "), p.detect
		e.Message = truncate("Virtual patch "+p.ID+" ("+e.CVE+"): "+mr.Message(), maxMessage)
	}
	if anomalyRule(e.RuleID) {
		// Marked on the request's events instead
		e.anomaly = true
	}
	for _, md := range mr.MatchedDatas() {
		if md.Variable().Name() == "" {
			continue
		}
		e.Variable = md.Variable().Name()
		if md.Key() != "" {
			e.Variable += ":" + truncate(md.Key(), maxKey)
		}
		e.Value = truncate(md.Value(), maxValue)
		break
	}
	in.matches = append(in.matches, e)
}

// ServeHTTP inspects the request, then hands it on: unchanged in detect,
// and in block unless a rule or the body limit refuses it.
func (w *WAF) ServeHTTP(rw http.ResponseWriter, r *http.Request, next caddyhttp.Handler) error {
	if w.waf == nil {
		return next.ServeHTTP(rw, r)
	}
	in := &inspection{set: w.set}
	ctx := context.WithValue(context.Background(), inspectionKey{}, in)
	tx := w.waf.WAF.(experimental.WAFWithOptions).NewTransactionWithOptions(experimental.Options{Context: ctx})
	defer tx.Close()

	client := clientAddress(r)
	refused, overLimit, err := w.inspect(tx, r, client)
	if err != nil {
		// Coraza couldn't read the body: the client went away, or it's
		// over a limit Caddy set. Caddy answers as it would without us.
		return caddyhttp.Error(http.StatusBadRequest, err)
	}
	interruption := tx.Interruption()
	wouldBlock := interruption != nil
	if d, ok := tx.(interface{ DetectionOnlyInterruption() *types.Interruption }); ok && d.DetectionOnlyInterruption() != nil {
		wouldBlock = true
	}
	if refused {
		wouldBlock = true
		in.matches = append(in.matches, Event{
			Message:  fmt.Sprintf("Request body over the inspection limit (%d bytes)", w.BodyLimit),
			Severity: "notice",
		})
	}
	blocked := w.Mode == ModeBlock && (interruption != nil || refused)

	var events []Event
	if len(in.matches) > 0 {
		base := Event{
			Time:       time.Now().UTC(),
			RequestID:  tx.ID(),
			Route:      w.Route,
			Client:     client,
			Method:     truncate(r.Method, maxMethod),
			Host:       truncate(r.Host, maxHost),
			Path:       truncate(r.URL.Path, maxPath),
			Blocked:    blocked,
			WouldBlock: wouldBlock,
		}
		if overLimit {
			base.OverLimit = OverPass
			if refused {
				base.OverLimit = OverRefuse
			}
		}
		for _, m := range in.matches {
			if m.anomaly {
				continue
			}
			e := base
			e.RuleID, e.Message, e.Severity, e.Variable, e.Value = m.RuleID, m.Message, m.Severity, m.Variable, m.Value
			e.Patch, e.CVE = m.Patch, m.CVE
			if m.patchDetect {
				// A local patch in detect: what it would do in block
				e.WouldBlock = true
			}
			events = append(events, e)
		}
		// Only the anomaly score matched: nothing else says why
		if len(events) == 0 {
			m := in.matches[0]
			e := base
			e.RuleID, e.Message, e.Severity = m.RuleID, m.Message, m.Severity
			events = append(events, e)
		}
	}

	if blocked {
		w.logRefused(r, client, events)
		if interruption != nil {
			// Not a body over the limit: large isn't hostile
			banHit(r, client)
			status := interruption.Status
			if status == 0 {
				status = http.StatusForbidden
			}
			return refuse(rw, r, status, tx.ID(), "The firewall blocked this request.")
		}
		return refuse(rw, r, http.StatusRequestEntityTooLarge, tx.ID(),
			"The request's body is larger than the firewall inspects.")
	}
	return w.serve(rw, r, next, client, events)
}

// RequestIDHeader carries a refused request's ID, as its events have it.
const RequestIDHeader = "X-Request-Id"

// refuse answers a request the firewall refuses: a short page, or JSON
// for a client that asks for it, with the request's ID so whoever sees it
// can find the events.
func refuse(rw http.ResponseWriter, r *http.Request, status int, id, why string) error {
	h := rw.Header()
	h.Set(RequestIDHeader, id)
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	if wantsJSON(r.Header.Get("Accept")) {
		h.Set("Content-Type", "application/json")
		rw.WriteHeader(status)
		return json.NewEncoder(rw).Encode(map[string]any{"error": why, "status": status, "request_id": id})
	}
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'")
	rw.WriteHeader(status)
	_, err := fmt.Fprintf(rw, refusedPage, status, http.StatusText(status), html.EscapeString(why), html.EscapeString(id))
	return err
}

// wantsJSON: the client asks for JSON and not for a page.
func wantsJSON(accept string) bool {
	a := strings.ToLower(accept)
	return strings.Contains(a, "json") && !strings.Contains(a, "text/html")
}

const refusedPage = `<!doctype html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width">
<title>%[1]d %[2]s</title>
<style>body{font:16px/1.5 system-ui,sans-serif;max-width:36em;margin:15vh auto;padding:0 1em;color:#222}
h1{font-size:1.4em}code{background:#f2f2f2;padding:.1em .3em;border-radius:3px}</style></head>
<body><h1>%[1]d %[2]s</h1><p>%[3]s</p>
<p>If you think this is a mistake, give the site's owner this request ID: <code>%[4]s</code></p></body></html>
`

// inspect runs the request phases. The body Coraza reads is put back in
// front of the rest, so whoever comes next reads the whole of it.
// overLimit says the body went past the limit; refused that over_limit
// refuses it.
func (w *WAF) inspect(tx types.Transaction, r *http.Request, client string) (refused, overLimit bool, err error) {
	port := 0
	if _, p, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		port, _ = strconv.Atoi(p)
	}
	server, sport := "", 0
	if addr, ok := r.Context().Value(http.LocalAddrContextKey).(net.Addr); ok {
		if h, p, err := net.SplitHostPort(addr.String()); err == nil {
			server = h
			sport, _ = strconv.Atoi(p)
		}
	}
	tx.ProcessConnection(client, port, server, sport)
	tx.ProcessURI(r.URL.RequestURI(), r.Method, r.Proto)
	for k, vs := range r.Header {
		for _, v := range vs {
			tx.AddRequestHeader(k, v)
		}
	}
	if r.Host != "" && r.Header.Get("Host") == "" {
		tx.AddRequestHeader("Host", r.Host)
		tx.SetServerName(r.Host)
	}
	// net/http keeps the length apart when it has read it some other way
	if r.ContentLength > 0 && r.Header.Get("Content-Length") == "" {
		tx.AddRequestHeader("Content-Length", strconv.FormatInt(r.ContentLength, 10))
	}
	for _, te := range r.TransferEncoding {
		tx.AddRequestHeader("Transfer-Encoding", te)
	}
	if it := tx.ProcessRequestHeaders(); it != nil {
		return false, false, nil
	}
	if r.Body != nil && r.Body != http.NoBody && tx.IsRequestBodyAccessible() {
		it, n, err := tx.ReadRequestBodyFrom(r.Body)
		if err != nil {
			return false, false, err
		}
		if it != nil {
			return false, false, nil
		}
		rest := r.Body
		if int64(n) >= w.BodyLimit {
			// Is there more than the limit? One byte says
			var one [1]byte
			m, _ := io.ReadFull(r.Body, one[:])
			if m == 1 {
				overLimit = true
				rest = readCloser{io.MultiReader(strings.NewReader(string(one[:])), r.Body), r.Body}
			}
		}
		read, err := tx.RequestBodyReader()
		if err != nil {
			return false, false, err
		}
		r.Body = readCloser{io.MultiReader(read, rest), r.Body}
		if overLimit {
			refused = w.overLimitAction(r.Header.Get("Content-Type")) == OverRefuse
		}
	}
	_, err = tx.ProcessRequestBody()
	return refused, overLimit, err
}

// overLimitAction is what over_limit says for a body of this type.
func (w *WAF) overLimitAction(contentType string) string {
	t, _, err := mime.ParseMediaType(contentType)
	if err == nil && slices.Contains(w.uploads, t) {
		return w.OverLimit.Uploads
	}
	return w.OverLimit.Others
}

type readCloser struct {
	io.Reader
	io.Closer
}

// clientAddress is the client as Caddy has it: from trusted proxies'
// headers when there are any, or the connection's address.
func clientAddress(r *http.Request) string {
	if ip, ok := caddyhttp.GetVar(r.Context(), caddyhttp.ClientIPVarKey).(string); ok && ip != "" {
		return ip
	}
	if h, _, err := net.SplitHostPort(r.RemoteAddr); err == nil {
		return h
	}
	return r.RemoteAddr
}

// Lengths events keep: enough to see what matched, never a whole body
const (
	maxMessage = 256
	maxKey     = 128
	maxValue   = 128
	maxMethod  = 16
	maxHost    = 256
	maxPath    = 512
)

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	// Cut on a rune boundary
	for n > 0 && n < len(s) && s[n]&0xc0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// Interface guards
var (
	_ caddy.Provisioner           = (*WAF)(nil)
	_ caddy.CleanerUpper          = (*WAF)(nil)
	_ caddy.Validator             = (*WAF)(nil)
	_ caddyhttp.MiddlewareHandler = (*WAF)(nil)
)
