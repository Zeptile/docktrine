package middleware

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

// A key can't prove that it's its owner, so a sensitive request made with
// one waits until they approve it in the browser. Sent again after that,
// unchanged, it goes through once.

const (
	localDB = "approval_db"
	// Longer than any real request, and still readable on the page
	maxApprovalBody = 1 << 20
)

// Approval is what a request that waits for one answers with.
type Approval struct {
	ID string `json:"id"`
	// The page where the key's owner approves it
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
	// Who approves it, and why it takes that
	Owner string `json:"owner"`
	Why   string `json:"why"`
}

func approvalRequest(c *fiber.Ctx, p *Principal) database.ApprovalRequest {
	return database.ApprovalRequest{KeyID: p.Key.ID, Method: c.Method(), URL: c.OriginalURL(),
		ContentType: c.Get(fiber.HeaderContentType), Body: c.Body()}
}

// useApproval lets a key's request count as confirmed when its owner
// approved exactly this one. That spends the approval, whatever comes of
// the request.
func useApproval(db *database.DB, c *fiber.Ctx, p *Principal) error {
	// Not db itself: fasthttp closes what has a Close when the request ends
	c.Locals(localDB, func() *database.DB { return db })
	if !p.Unconfirmed {
		return nil
	}
	if has, err := db.HasApproval(p.Key.ID); err != nil || !has {
		return err
	}
	used, err := db.UseApproval(approvalRequest(c, p))
	if used {
		p.Unconfirmed = false
		AuditDetail(c, "approved_by", p.User.Username)
	}
	return err
}

func askApproval(c *fiber.Ctx, p *Principal, reason string) error {
	open, _ := c.Locals(localDB).(func() *database.DB)
	if open == nil || p.User == nil {
		return c.Status(403).JSON(fiber.Map{"error": "This needs the approval of the API key's owner"})
	}
	db := open()
	if err := readable(c); err != nil {
		return c.Status(400).JSON(fiber.Map{"error": "This needs the approval of the API key's owner, who couldn't tell what it does: " + err.Error()})
	}
	action, _ := c.Locals(localAction).(string)
	a, err := db.AskApproval(approvalRequest(c, p), action, reason, ClientIP(c))
	if action != "" {
		AuditDetail(c, "for", action)
	}
	AuditAction(c, "auth.approval_asked")
	switch {
	case errors.Is(err, database.ErrApprovalDenied):
		return c.Status(403).JSON(fiber.Map{"error": fmt.Sprintf("%s denied this request. It can be asked for again after %s",
			p.User.Username, a.ExpiresAt.UTC().Format("15:04 UTC"))})
	case errors.Is(err, database.ErrTooManyApprovals):
		return c.Status(429).JSON(fiber.Map{"error": "Too many requests of this API key wait for approval. Approve or deny some, or wait 10 minutes"})
	case err != nil:
		logger.Error(err, "Failed to ask for approval")
		return c.Status(500).JSON(fiber.Map{"error": "Failed to ask for approval"})
	}
	c.Locals(localOutcome, database.AuditOK)
	why := "this needs " + p.User.Username + "'s approval"
	if reason != "" {
		why += ": " + reason
	}
	link := approvalBase(c) + "/#/approve/" + a.ID
	return c.Status(403).JSON(fiber.Map{
		"error": fmt.Sprintf("%s%s. Open %s and approve it, then send the same request again before %s",
			strings.ToUpper(why[:1]), why[1:], link, a.ExpiresAt.UTC().Format("15:04 UTC")),
		"reason":   reason,
		"approval": Approval{ID: a.ID, URL: link, ExpiresAt: a.ExpiresAt, Owner: p.User.Username, Why: why},
	})
}

// approvalBase is Docktrine's address: DOCKTRINE_URL, or else the one the
// request came to.
func approvalBase(c *fiber.Ctx) string {
	if base := strings.TrimRight(strings.TrimSpace(os.Getenv("DOCKTRINE_URL")), "/"); base != "" {
		return base
	}
	return strings.TrimRight(c.BaseURL(), "/")
}

// readable refuses a request that could read one way to its approver and
// another to the handler: only plain JSON, without repeated fields.
func readable(c *fiber.Ctx) error {
	if c.Get(fiber.HeaderContentEncoding) != "" {
		return errors.New("send it without a content encoding")
	}
	body := c.Body()
	if len(body) == 0 {
		return nil
	}
	if kind, _, err := mime.ParseMediaType(c.Get(fiber.HeaderContentType)); err != nil || kind != fiber.MIMEApplicationJSON {
		return errors.New("send it as application/json")
	}
	if len(body) > maxApprovalBody {
		return errors.New("it's larger than 1 MB")
	}
	if !utf8.Valid(body) || !json.Valid(body) {
		return errors.New("its body isn't valid JSON")
	}
	return uniqueFields(json.NewDecoder(bytes.NewReader(body)))
}

// uniqueFields walks valid JSON.
func uniqueFields(d *json.Decoder) error {
	type level struct {
		fields map[string]bool // nil in a list
		value  bool            // a field's value comes next
	}
	var stack []level
	for {
		token, err := d.Token()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if t, ok := token.(json.Delim); ok && (t == '}' || t == ']') {
			stack = stack[:len(stack)-1]
			continue
		}
		if n := len(stack); n > 0 && stack[n-1].fields != nil {
			top := &stack[n-1]
			if !top.value {
				name, _ := token.(string)
				if top.fields[name] {
					return fmt.Errorf("it has %q twice", name)
				}
				top.fields[name], top.value = true, true
				continue
			}
			top.value = false
		}
		switch token {
		case json.Delim('{'):
			stack = append(stack, level{fields: map[string]bool{}})
		case json.Delim('['):
			stack = append(stack, level{})
		}
	}
}
