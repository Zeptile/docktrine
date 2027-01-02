package storage

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"
)

// LinkSender writes to links, for who has those and no key: a node. It
// connects to the same addresses as S3 does, and checks certificates.
type LinkSender struct{ client *http.Client }

// NewLinkSender trusts the authority ca, PEM, in place of the public ones if
// there is one.
func NewLinkSender(ca string) (*LinkSender, error) {
	if ca != "" {
		var err error
		if ca, err = CheckCA(ca); err != nil {
			return nil, err
		}
	}
	return &LinkSender{client: s3Client(ca)}, nil
}

// Reach says whether there is a server at address that answers, whatever it
// says: a plain question, without a key.
func (l *LinkSender) Reach(ctx context.Context, address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Host == "" {
		return errors.New("not an address")
	}
	s := &S3{host: u.Host, client: l.client, pause: s3Pause, stall: 15 * time.Second}
	resp, err := s.send(ctx, call{method: http.MethodGet, link: address})
	var said *answerError
	if errors.As(err, &said) {
		return nil
	}
	if err == nil {
		resp.Body.Close()
	}
	return err
}

// Put sends body to a link, with its checksum, and gives the store's name for
// it, the ETag. It tries twice only: who gives out links has other ways. Its
// errors don't have the link in them.
func (l *LinkSender) Put(ctx context.Context, link string, body []byte) (etag string, err error) {
	u, err := url.Parse(link)
	if err != nil || u.Host == "" || u.Scheme != "https" && u.Scheme != "http" {
		return "", errors.New("not a link")
	}
	s := &S3{host: u.Host, client: l.client, pause: s3Pause, stall: s3Stall}
	_, header, err := s.read(ctx, call{method: http.MethodPut, link: link, body: body, most: 2})
	if err != nil {
		return "", err
	}
	if etag = header.Get("ETag"); etag == "" {
		return "", errors.New(u.Host + " took a part and doesn't say its name")
	}
	return etag, nil
}
