package storage

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	// The links that are used at once, in case the clocks differ
	tryLink = 5 * time.Minute
	// How long a link of one second may go on working
	tryExpiry = 20 * time.Second
	// How long the object is locked that nobody should be able to delete.
	// The clocks may differ by less
	tryLock = 15 * time.Second
)

// Try finds out what a bucket can do by doing it, in a folder of its own that
// it removes again. It takes a few seconds. An error says why the bucket can't
// be used at all, or that it isn't known: a server that is away for a moment
// must not count as one that can do less.
func (s *S3) Try(ctx context.Context) (can Provides, err error) {
	// Nothing is refused here for not being known yet
	all := *s
	all.provides = Provides{Ranges: true, Large: true, Links: true, PutNew: true, Versions: true, Lock: true}
	t := &trial{s: &all, dir: "check/" + strings.ToLower(rand.Text()) + "/"}
	defer func() {
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		defer cancel()
		t.cleanUp(ctx)
	}()
	if err := t.basics(ctx); err != nil {
		return Provides{}, err
	}
	for _, f := range []struct {
		what string
		can  *bool
		try  func(context.Context) (bool, error)
	}{
		{"reading parts of an object", &can.Ranges, t.ranges},
		{"an upload in parts", &can.Large, t.large},
		{"links", &can.Links, t.links},
		{"writing only if it isn't there", &can.PutNew, t.putNew},
		{"old versions", &can.Versions, t.versions},
		{"locking an object", &can.Lock, func(ctx context.Context) (bool, error) {
			// There is no lock without versions
			return can.Versions && t.lockable(ctx), nil
		}},
	} {
		yes, err := f.try(ctx)
		if err != nil && !isNo(err) {
			return Provides{}, fmt.Errorf("trying %s: %w", f.what, err)
		}
		*f.can = yes && err == nil
	}
	return can, nil
}

// isNo: the server answered, and it wasn't that it has too much to do.
func isNo(err error) bool {
	var e *answerError
	if errors.As(err, &e) {
		return !e.again() || e.status == http.StatusInternalServerError
	}
	return errors.Is(err, errNoParts) || errors.Is(err, ErrRange) || errors.Is(err, ErrNotFound) || errors.Is(err, ErrNoUpload)
}

type trial struct {
	s   *S3
	dir string
	// Until when an object is locked, and can't be removed
	locked time.Time
}

func (t *trial) put(ctx context.Context, name, text string) error {
	return t.s.Put(ctx, t.dir+name, int64(len(text)), strings.NewReader(text))
}

// has says whether an object, or a part of it, is this.
func (t *trial) has(ctx context.Context, name string, from, to int64, want []byte) (bool, error) {
	r, _, err := t.s.Get(ctx, t.dir+name, from, to)
	if err != nil {
		return false, err
	}
	defer r.Close()
	got, err := io.ReadAll(r)
	return bytes.Equal(got, want), err
}

// basics is what nothing works without.
func (t *trial) basics(ctx context.Context) error {
	wrong := func(what string) error {
		return fmt.Errorf("%s can't be used: %s", t.s.host, what)
	}
	for _, text := range []string{"first", "second one"} {
		if err := t.put(ctx, "a", text); err != nil {
			return err
		}
		if is, err := t.has(ctx, "a", 0, End, []byte(text)); err != nil {
			return err
		} else if !is {
			return wrong("what is read isn't what was written last")
		}
		if o, err := t.s.Stat(ctx, t.dir+"a"); err != nil {
			return err
		} else if o.Size != int64(len(text)) {
			return wrong("it gives a wrong size for an object")
		}
	}
	names := []string{"b", "c", "d/e"}
	for _, name := range names {
		if err := t.put(ctx, name, name); err != nil {
			return err
		}
	}
	for after, want := range map[string]string{"": "a b c d/e", "b": "c d/e"} {
		if after != "" {
			after = t.dir + after
		}
		objects, more, err := t.s.List(ctx, t.dir, after)
		if err != nil {
			return err
		}
		var got []string
		for _, o := range objects {
			got = append(got, strings.TrimPrefix(o.Name, t.dir))
		}
		if more || strings.Join(got, " ") != want {
			return wrong("it doesn't list every object")
		}
	}
	if err := t.s.Delete(ctx, t.dir+"b", t.dir+"c", t.dir+"d/e"); err != nil {
		return err
	}
	if _, err := t.s.Stat(ctx, t.dir+"b"); err == nil {
		return wrong("an object that was deleted is still there")
	} else if !errors.Is(err, ErrNotFound) {
		return err
	}
	return nil
}

func (t *trial) ranges(ctx context.Context) (bool, error) {
	text := "0123456789"
	if err := t.put(ctx, "a", text); err != nil {
		return false, err
	}
	for _, r := range []struct {
		from, to int64
		want     string
	}{{2, 5, "234"}, {7, End, "789"}, {7, 99, "789"}} {
		if is, err := t.has(ctx, "a", r.from, r.to, []byte(r.want)); !is || err != nil {
			return false, err
		}
	}
	_, err := t.has(ctx, "a", 10, 12, nil)
	if !errors.Is(err, ErrRange) {
		return false, err
	}
	return true, nil
}

// large is an upload in two parts, as anything over 5 GB needs.
func (t *trial) large(ctx context.Context) (bool, error) {
	body := make([]byte, MinPart+1000)
	rand.Read(body)
	name := t.dir + "large"
	upload, err := t.s.NewUpload(ctx, name)
	if err != nil {
		return false, err
	}
	defer t.s.GiveUp(context.WithoutCancel(ctx), name, upload)
	var parts []Part
	for i, b := range [][]byte{body[:MinPart], body[MinPart:]} {
		p, err := t.s.PutPart(ctx, name, upload, i+1, int64(len(b)), bytes.NewReader(b))
		if err != nil {
			return false, err
		}
		parts = append(parts, p)
	}
	if err := t.s.Finish(ctx, name, upload, parts); err != nil {
		return false, err
	}
	return t.has(ctx, "large", 0, End, body)
}

// links must work, be for one object and one method only, and run out.
func (t *trial) links(ctx context.Context) (bool, error) {
	if err := t.put(ctx, "a", "by link"); err != nil {
		return false, err
	}
	name := t.dir + "a"
	get, err := t.s.Link(name, http.MethodGet, tryLink)
	if err != nil {
		return false, err
	}
	put, err := t.s.Link(name, http.MethodPut, tryLink)
	if err != nil {
		return false, err
	}
	other, err := t.s.Link(t.dir+"other", http.MethodGet, tryLink)
	if err != nil {
		return false, err
	}
	mixed, _, _ := strings.Cut(get, "?")
	_, signed, _ := strings.Cut(other, "?")
	for _, l := range []struct {
		method, link, body string
		ok                 bool
		want               string
	}{
		{http.MethodGet, get, "", true, "by link"},
		{http.MethodPut, put, "written by link", true, ""},
		{http.MethodGet, get, "", true, "written by link"},
		{http.MethodGet, put, "", false, ""},
		{http.MethodPut, get, "not allowed", false, ""},
		{http.MethodGet, mixed + "?" + signed, "", false, ""},
	} {
		status, text, err := t.follow(ctx, l.method, l.link, l.body)
		if err != nil {
			return false, err
		}
		if (status == http.StatusOK) != l.ok || l.want != "" && text != l.want {
			return false, nil
		}
	}
	// A new one each time would never run out
	short, err := t.s.Link(name, http.MethodGet, time.Second)
	if err != nil {
		return false, err
	}
	for end := time.Now().Add(tryExpiry); time.Now().Before(end); {
		if err := wait(ctx, time.Second); err != nil {
			return false, err
		}
		status, _, err := t.follow(ctx, http.MethodGet, short, "")
		if err != nil {
			return false, err
		}
		if status >= 400 && status < 500 {
			return true, nil
		}
	}
	return false, nil
}

// follow uses a link as someone without the keys does.
func (t *trial) follow(ctx context.Context, method, link, body string) (status int, text string, err error) {
	err = t.s.repeat(ctx, call{}, func() error {
		ctx, cancel := context.WithTimeout(ctx, t.s.stall)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, method, link, strings.NewReader(body))
		if err != nil {
			return errors.New("the link isn't valid")
		}
		resp, err := t.s.client.Do(req)
		if err != nil {
			// Without the link, which others could use
			var u *url.Error
			if errors.As(err, &u) {
				err = u.Err
			}
			return fmt.Errorf("the connection to %s broke: %w", t.s.host, err)
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		if err != nil {
			return fmt.Errorf("the connection to %s broke: %w", t.s.host, err)
		}
		status, text = resp.StatusCode, string(b)
		if status == http.StatusTooManyRequests || status >= 500 {
			return t.s.refused(status, errorCode(b))
		}
		return nil
	})
	return status, text, err
}

func wait(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// putNew writes again what is there, in one go and as an upload in parts, and
// looks which one is there then.
func (t *trial) putNew(ctx context.Context) (bool, error) {
	fresh := func(text string) error {
		return t.s.PutNew(ctx, t.dir+"new", int64(len(text)), strings.NewReader(text))
	}
	if err := fresh("the first"); err != nil {
		return false, err
	}
	if err := fresh("the second"); !errors.Is(err, ErrExists) {
		return false, err
	}
	name := t.dir + "new"
	upload, err := t.s.NewUpload(ctx, name)
	if err != nil {
		return false, err
	}
	defer t.s.GiveUp(context.WithoutCancel(ctx), name, upload)
	text := "the third"
	p, err := t.s.PutPart(ctx, name, upload, 1, int64(len(text)), strings.NewReader(text))
	if err != nil {
		return false, err
	}
	key, err := t.s.key(name)
	if err != nil {
		return false, err
	}
	if err := t.s.finish(ctx, key, upload, []Part{p}, true); !errors.Is(err, ErrExists) {
		return false, err
	}
	return t.has(ctx, "new", 0, End, []byte("the first"))
}

type objectVersion struct{ Key, VersionId string }

// old is every version of the trial's objects, and the marks that deleting
// leaves.
func (t *trial) old(ctx context.Context) (versions, marks []objectVersion, err error) {
	var l struct {
		Version, DeleteMarker []objectVersion
	}
	err = t.s.ask(ctx, call{method: http.MethodGet, query: url.Values{"versions": {""}, "prefix": {t.s.prefix + t.dir}}}, "ListVersionsResult", &l)
	return l.Version, l.DeleteMarker, err
}

// readVersion is what a version holds.
func (t *trial) readVersion(ctx context.Context, v objectVersion) (string, error) {
	b, _, err := t.s.read(ctx, call{method: http.MethodGet, key: v.Key, query: url.Values{"versionId": {v.VersionId}}})
	return string(b), err
}

func (t *trial) versions(ctx context.Context) (bool, error) {
	for _, text := range []string{"an old version", "a new version"} {
		if err := t.put(ctx, "version", text); err != nil {
			return false, err
		}
	}
	versions, _, err := t.old(ctx)
	if err != nil {
		return false, err
	}
	for _, v := range versions {
		if v.Key != t.s.prefix+t.dir+"version" || v.VersionId == "" {
			continue
		}
		if text, err := t.readVersion(ctx, v); err == nil && text == "an old version" {
			return true, nil
		} else if err != nil && !isNo(err) {
			return false, err
		}
	}
	return false, nil
}

// lockable locks an object for some seconds and tries to delete it.
func (t *trial) lockable(ctx context.Context) bool {
	key := t.s.prefix + t.dir + "locked"
	until := time.Now().Add(tryLock)
	_, header, err := t.s.read(ctx, call{method: http.MethodPut, key: key, body: []byte("locked"), header: map[string]string{
		"X-Amz-Object-Lock-Mode":              "GOVERNANCE",
		"X-Amz-Object-Lock-Retain-Until-Date": until.UTC().Format(time.RFC3339),
	}})
	if err != nil {
		return false
	}
	v := objectVersion{key, header.Get("X-Amz-Version-Id")}
	if v.VersionId == "" {
		return false
	}
	t.locked = until
	err = t.s.remove(ctx, key, url.Values{"versionId": {v.VersionId}})
	if err == nil || !isNo(err) {
		return false
	}
	text, err := t.readVersion(ctx, v)
	return err == nil && text == "locked"
}

// cleanUp removes what it can. A bucket may keep versions whatever it's asked,
// which is what it's for.
func (t *trial) cleanUp(ctx context.Context) {
	var names []string
	for o, err := range All(ctx, t.s, t.dir) {
		if err != nil {
			break
		}
		names = append(names, o.Name)
	}
	t.s.Delete(ctx, names...)
	if !t.locked.IsZero() {
		wait(ctx, time.Until(t.locked)+time.Second)
	}
	versions, marks, err := t.old(ctx)
	if err != nil {
		return
	}
	for _, v := range append(versions, marks...) {
		if v.VersionId != "" && strings.HasPrefix(v.Key, t.s.prefix+t.dir) {
			t.s.remove(ctx, v.Key, url.Values{"versionId": {v.VersionId}})
		}
	}
}
