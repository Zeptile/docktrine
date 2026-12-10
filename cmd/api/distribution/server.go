// Package distribution serves the built-in registry over the OCI
// distribution spec's /v2 API, which docker push and pull speak, from
// Docktrine's own server: at Docktrine's address, behind its proxy and
// certificate. The content is in internal/registry.
package distribution

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"

	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/gofiber/fiber/v2"
)

type Server struct {
	db     *database.DB
	store  *registry.Store
	signer *registry.Signer
	// DOCKTRINE_URL
	publicURL string
}

func New(db *database.DB, store *registry.Store, publicURL string) *Server {
	return &Server{db: db, store: store, signer: store.Signer(), publicURL: publicURL}
}

// Mount adds the registry's routes to the app.
func (s *Server) Mount(app *fiber.App) {
	app.Get("/v2/token", s.Token)
	app.Post("/v2/token", s.Token)
	app.All("/v2", s.Route)
	app.All("/v2/*", s.Route)
}

var (
	tagsPath     = regexp.MustCompile(`^(.+)/tags/list$`)
	manifestPath = regexp.MustCompile(`^(.+)/manifests/([^/]+)$`)
	uploadsPath  = regexp.MustCompile(`^(.+)/blobs/uploads/?$`)
	uploadPath   = regexp.MustCompile(`^(.+)/blobs/uploads/([^/]+)$`)
	blobPath     = regexp.MustCompile(`^(.+)/blobs/([^/]+)$`)
)

func setVersionHeader(c *fiber.Ctx) {
	c.Set("Docker-Distribution-API-Version", "registry/2.0")
}

// Route answers every /v2 request.
func (s *Server) Route(c *fiber.Ctx) error {
	setVersionHeader(c)
	path := strings.Trim(strings.TrimPrefix(c.Path(), "/v2"), "/")
	method := c.Method()

	id, err := s.authenticate(c)
	if err != nil {
		if c.Response().StatusCode() == 401 {
			return nil
		}
		logger.Error(err, "Failed to check registry credentials")
		return replyError(c, &registry.Error{Status: 500, Code: "UNKNOWN", Message: "couldn't check the credentials"})
	}

	// The version check, which Docker uses to find out how to log in
	if path == "" {
		if id == nil {
			return s.challenge(c, "", "", "", "")
		}
		return c.JSON(fiber.Map{})
	}

	if path == catalogRepo && (method == fiber.MethodGet || method == fiber.MethodHead) {
		if !id.can(catalogRepo, registry.Pull) {
			return s.deny(c, id, catalogRepo, registry.Pull)
		}
		return s.catalog(c)
	}

	var repo string
	var handle func() error
	need := registry.Pull
	switch {
	case match(tagsPath, path, &repo):
		handle = func() error { return s.tags(c, repo) }
	case match(manifestPath, path, &repo):
		reference := manifestPath.FindStringSubmatch(path)[2]
		switch method {
		case fiber.MethodGet, fiber.MethodHead:
			handle = func() error { return s.getManifest(c, repo, reference) }
		case fiber.MethodPut:
			need = registry.Push
			handle = func() error { return s.putManifest(c, id, repo, reference) }
		case fiber.MethodDelete:
			need = registry.Delete
			handle = func() error { return s.deleteManifest(c, id, repo, reference) }
		}
	case match(uploadsPath, path, &repo):
		if method == fiber.MethodPost {
			need = registry.Push
			handle = func() error { return s.startUpload(c, id, repo) }
		}
	case match(uploadPath, path, &repo):
		uploadID := uploadPath.FindStringSubmatch(path)[2]
		need = registry.Push
		switch method {
		case fiber.MethodGet, fiber.MethodHead:
			handle = func() error { return s.uploadStatus(c, repo, uploadID) }
		case fiber.MethodPatch:
			handle = func() error { return s.patchUpload(c, repo, uploadID) }
		case fiber.MethodPut:
			handle = func() error { return s.finishUpload(c, repo, uploadID) }
		case fiber.MethodDelete:
			handle = func() error { return s.cancelUpload(c, repo, uploadID) }
		}
	case match(blobPath, path, &repo):
		reference := blobPath.FindStringSubmatch(path)[2]
		switch method {
		case fiber.MethodGet, fiber.MethodHead:
			handle = func() error { return s.getBlob(c, id, repo, reference) }
		case fiber.MethodDelete:
			need = registry.Delete
			handle = func() error {
				return replyError(c, &registry.Error{Status: 405, Code: "UNSUPPORTED",
					Message: "blobs can't be deleted one by one; delete tags, then clean up unused space"})
			}
		}
	default:
		return replyError(c, &registry.Error{Status: 404, Code: "NAME_UNKNOWN", Message: "no such registry path"})
	}
	if handle == nil {
		return replyError(c, &registry.Error{Status: 405, Code: "UNSUPPORTED", Message: method + " isn't supported here"})
	}
	if !registry.ValidRepo(repo) {
		return replyError(c, &registry.Error{Status: 400, Code: "NAME_INVALID",
			Message: fmt.Sprintf("%q is not a valid repository name: use lowercase letters, digits, and . _ - /", repo)})
	}
	if !id.can(repo, need) {
		return s.deny(c, id, repo, need)
	}
	return handle()
}

// deny answers a request its identity may not make. Without credentials,
// or with a token for something else, that's a challenge: Docker gets a
// token for this scope, which says no again if the permission is missing.
func (s *Server) deny(c *fiber.Ctx, id *identity, repo, need string) error {
	actions := need
	if need == registry.Push {
		actions = "pull,push"
	}
	if id == nil {
		return s.challenge(c, repo, actions, "", "")
	}
	if id.claims != nil && strings.HasPrefix(strings.ToLower(c.Get(fiber.HeaderAuthorization)), "bearer ") {
		s.audit(c, id, auditAction(c, need), "image:"+repo, 401, map[string]any{"missing_permission": string(permissionFor[need])})
		return s.challenge(c, repo, actions, "insufficient_scope", refusal(repo, need))
	}
	return s.refuse(c, id, repo, need)
}

func match(re *regexp.Regexp, path string, repo *string) bool {
	m := re.FindStringSubmatch(path)
	if m == nil {
		return false
	}
	*repo = m[1]
	return true
}

// refuse answers 403, saying which permission is missing.
func (s *Server) refuse(c *fiber.Ctx, id *identity, repo, action string) error {
	s.audit(c, id, auditAction(c, action), "image:"+repo, 403, map[string]any{"missing_permission": string(permissionFor[action])})
	return replyError(c, &registry.Error{Status: 403, Code: "DENIED", Message: refusal(repo, action)})
}

// refusal says which permission is missing where.
func refusal(repo, action string) string {
	where := "everywhere"
	if repo != catalogRepo {
		where = "on app " + registry.AppOf(repo)
	}
	return fmt.Sprintf("you need the %q permission %s", permissionFor[action], where)
}

func auditAction(c *fiber.Ctx, action string) string {
	if c.Method() == fiber.MethodGet || c.Method() == fiber.MethodHead {
		return "registry.read"
	}
	return "registry." + action
}

// replyError answers in the spec's error format.
func replyError(c *fiber.Ctx, err error) error {
	var e *registry.Error
	if !errors.As(err, &e) {
		logger.Error(err, "Registry request failed")
		e = &registry.Error{Status: 500, Code: "UNKNOWN", Message: "the registry failed: " + err.Error()}
	}
	return c.Status(e.Status).JSON(fiber.Map{
		"errors": []fiber.Map{{"code": e.Code, "message": e.Message}},
	})
}

// body is the request's body, read as it arrives: layers can be gigabytes.
func body(c *fiber.Ctx) io.Reader {
	if c.Request().IsBodyStream() {
		return c.Context().RequestBodyStream()
	}
	return bytes.NewReader(c.Body())
}

func (s *Server) catalog(c *fiber.Ctx) error {
	repos, err := s.store.Repositories()
	if err != nil {
		return replyError(c, err)
	}
	page, link := paginate(repos, c.Query("last"), c.QueryInt("n", 0))
	if link != "" {
		c.Set("Link", fmt.Sprintf(`</v2/_catalog?last=%s&n=%d>; rel="next"`, link, c.QueryInt("n", 0)))
	}
	return c.JSON(fiber.Map{"repositories": page})
}

func (s *Server) tags(c *fiber.Ctx, repo string) error {
	tags, err := s.store.Tags(repo)
	if err != nil {
		return replyError(c, err)
	}
	if len(tags) == 0 {
		if exists, err := s.store.Exists(repo); err != nil || !exists {
			return replyError(c, &registry.Error{Status: 404, Code: "NAME_UNKNOWN", Message: "repository " + repo + " doesn't exist"})
		}
	}
	page, link := paginate(tags, c.Query("last"), c.QueryInt("n", 0))
	if link != "" {
		c.Set("Link", fmt.Sprintf(`</v2/%s/tags/list?last=%s&n=%d>; rel="next"`, repo, link, c.QueryInt("n", 0)))
	}
	return c.JSON(fiber.Map{"name": repo, "tags": page})
}

// paginate returns the names after last, at most n of them when n > 0,
// and the last one returned when more follow.
func paginate(names []string, last string, n int) ([]string, string) {
	start := 0
	if last != "" {
		for start < len(names) && names[start] <= last {
			start++
		}
	}
	page := names[start:]
	if n > 0 && len(page) > n {
		return page[:n], page[n-1]
	}
	return page, ""
}

func (s *Server) getManifest(c *fiber.Ctx, repo, reference string) error {
	m, content, err := s.store.GetManifest(repo, reference)
	if err != nil {
		return replyError(c, err)
	}
	c.Set(fiber.HeaderContentType, m.MediaType)
	c.Set("Docker-Content-Digest", m.Digest)
	c.Set(fiber.HeaderETag, `"`+m.Digest+`"`)
	if c.Method() == fiber.MethodHead {
		return headLength(c, int64(len(content)))
	}
	return c.Send(content)
}

// headLength answers a HEAD request with the length a GET's body would have.
func headLength(c *fiber.Ctx, n int64) error {
	c.Status(200)
	c.Response().SkipBody = true
	c.Response().Header.SetContentLength(int(n))
	return nil
}

func (s *Server) putManifest(c *fiber.Ctx, id *identity, repo, reference string) error {
	content, err := io.ReadAll(io.LimitReader(body(c), registry.MaxManifestSize+1))
	if err != nil {
		return replyError(c, &registry.Error{Status: 400, Code: "MANIFEST_INVALID", Message: "couldn't read the manifest"})
	}
	digest, err := s.store.PutManifest(repo, reference, c.Get(fiber.HeaderContentType), content, id.name())
	if err != nil {
		if !registry.IsDigest(reference) {
			s.audit(c, id, "registry.push", "image:"+repo+":"+reference, statusOf(err), map[string]any{"error": err.Error()})
		}
		return replyError(c, err)
	}
	// Manifests pushed by digest are an index's platforms, pushed before
	// it; the push is recorded once, with its tag
	if !registry.IsDigest(reference) {
		s.audit(c, id, "registry.push", "image:"+repo+":"+reference, 201, map[string]any{"digest": digest})
		logger.Info(fmt.Sprintf("%s pushed %s:%s (%s)", id.name(), repo, reference, digest))
	}
	c.Set(fiber.HeaderLocation, "/v2/"+repo+"/manifests/"+digest)
	c.Set("Docker-Content-Digest", digest)
	return reply(c, 201)
}

func statusOf(err error) int {
	var e *registry.Error
	if errors.As(err, &e) {
		return e.Status
	}
	return 500
}

func (s *Server) deleteManifest(c *fiber.Ctx, id *identity, repo, reference string) error {
	target := "image:" + repo + ":" + reference
	if registry.IsDigest(reference) {
		target = "image:" + repo + "@" + reference
	}
	if err := s.store.DeleteManifest(repo, reference); err != nil {
		s.audit(c, id, "registry.delete", target, statusOf(err), map[string]any{"error": err.Error()})
		return replyError(c, err)
	}
	s.audit(c, id, "registry.delete", target, 202, nil)
	return reply(c, 202)
}

func (s *Server) getBlob(c *fiber.Ctx, id *identity, repo, reference string) error {
	if c.Method() == fiber.MethodHead {
		size, err := s.store.StatBlob(repo, reference)
		if err != nil {
			return replyError(c, err)
		}
		// Docker checks for layers before a push and skips the ones that
		// are there: keep them until the manifest arrives
		if id.can(repo, registry.Push) {
			s.store.TouchBlob(repo, reference)
		}
		c.Set("Docker-Content-Digest", reference)
		c.Set(fiber.HeaderContentType, "application/octet-stream")
		return headLength(c, size)
	}
	f, size, err := s.store.OpenBlob(repo, reference)
	if err != nil {
		return replyError(c, err)
	}
	c.Set("Docker-Content-Digest", reference)
	c.Set(fiber.HeaderContentType, "application/octet-stream")
	c.Context().SetBodyStream(f, int(size))
	return nil
}

func (s *Server) startUpload(c *fiber.Ctx, id *identity, repo string) error {
	// Cross-repository mount: a layer this person can pull from another
	// repository doesn't need uploading again
	if mount, from := c.Query("mount"), c.Query("from"); mount != "" && from != "" && registry.ValidRepo(from) && id.can(from, registry.Pull) {
		_, ok, err := s.store.Mount(repo, from, mount)
		if err != nil {
			var e *registry.Error
			if !errors.As(err, &e) {
				return replyError(c, err)
			}
		}
		if ok {
			c.Set(fiber.HeaderLocation, "/v2/"+repo+"/blobs/"+mount)
			c.Set("Docker-Content-Digest", mount)
			return reply(c, 201)
		}
	}

	uploadID, err := s.store.StartUpload(repo)
	if err != nil {
		return replyError(c, err)
	}
	// A monolithic upload: the whole blob with the POST
	if digest := c.Query("digest"); digest != "" {
		if _, err := s.store.FinishUpload(repo, uploadID, digest, body(c)); err != nil {
			s.store.CancelUpload(repo, uploadID)
			return replyError(c, err)
		}
		c.Set(fiber.HeaderLocation, "/v2/"+repo+"/blobs/"+digest)
		c.Set("Docker-Content-Digest", digest)
		return reply(c, 201)
	}
	return uploadAccepted(c, repo, uploadID, 0)
}

// uploadAccepted says where to send the rest of an upload, and how much
// has arrived.
func uploadAccepted(c *fiber.Ctx, repo, uploadID string, size int64) error {
	end := size - 1
	if end < 0 {
		end = 0
	}
	c.Set(fiber.HeaderLocation, "/v2/"+repo+"/blobs/uploads/"+uploadID)
	c.Set("Docker-Upload-UUID", uploadID)
	c.Set(fiber.HeaderRange, fmt.Sprintf("0-%d", end))
	c.Set("OCI-Chunk-Min-Length", "0")
	return reply(c, 202)
}

func (s *Server) uploadStatus(c *fiber.Ctx, repo, uploadID string) error {
	size, err := s.store.UploadSize(repo, uploadID)
	if err != nil {
		return replyError(c, err)
	}
	if err := uploadAccepted(c, repo, uploadID, size); err != nil {
		return err
	}
	return reply(c, 204)
}

func (s *Server) patchUpload(c *fiber.Ctx, repo, uploadID string) error {
	from := int64(-1)
	if r := strings.TrimPrefix(c.Get(fiber.HeaderContentRange), "bytes "); r != "" {
		start, _, _ := strings.Cut(r, "-")
		n, err := strconv.ParseInt(strings.TrimSpace(start), 10, 64)
		if err != nil {
			return replyError(c, &registry.Error{Status: 400, Code: "BLOB_UPLOAD_INVALID", Message: "invalid Content-Range"})
		}
		from = n
	}
	size, err := s.store.AppendUpload(repo, uploadID, from, body(c))
	if err != nil {
		var e *registry.Error
		if errors.As(err, &e) && e.Status == 416 {
			c.Set(fiber.HeaderLocation, "/v2/"+repo+"/blobs/uploads/"+uploadID)
			c.Set(fiber.HeaderRange, fmt.Sprintf("0-%d", max(size-1, 0)))
		}
		return replyError(c, err)
	}
	return uploadAccepted(c, repo, uploadID, size)
}

func (s *Server) finishUpload(c *fiber.Ctx, repo, uploadID string) error {
	digest := c.Query("digest")
	if digest == "" {
		return replyError(c, &registry.Error{Status: 400, Code: "DIGEST_INVALID", Message: "say the blob's digest with ?digest="})
	}
	if _, err := s.store.FinishUpload(repo, uploadID, digest, body(c)); err != nil {
		return replyError(c, err)
	}
	c.Set(fiber.HeaderLocation, "/v2/"+repo+"/blobs/"+digest)
	c.Set("Docker-Content-Digest", digest)
	return reply(c, 201)
}

func (s *Server) cancelUpload(c *fiber.Ctx, repo, uploadID string) error {
	if err := s.store.CancelUpload(repo, uploadID); err != nil {
		return replyError(c, err)
	}
	return reply(c, 204)
}

// reply answers with a status and no body.
func reply(c *fiber.Ctx, status int) error {
	c.Status(status)
	return nil
}
