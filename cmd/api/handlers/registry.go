package handlers

import (
	"fmt"
	"sort"
	"strings"

	"github.com/Zeptile/docktrine/cmd/api/distribution"
	"github.com/Zeptile/docktrine/cmd/api/middleware"
	"github.com/Zeptile/docktrine/internal/access"
	"github.com/Zeptile/docktrine/internal/database"
	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/Zeptile/docktrine/internal/registry"
	"github.com/distribution/reference"
	"github.com/gofiber/fiber/v2"
)

// SetRegistry gives the handlers the built-in registry; nil when it's off.
func (h *Handler) SetRegistry(b *registry.Builtin) {
	h.registry = b
}

// registryHost is the host image names in the built-in registry use: the
// one in DOCKTRINE_URL, else the one the request came in at.
func (h *Handler) registryHost(c *fiber.Ctx) string {
	if h.registry == nil {
		return ""
	}
	if h.registry.Public != "" {
		return h.registry.Public
	}
	_, host := distribution.BaseURL(c, PublicURL())
	return host
}

func (h *Handler) needRegistry(c *fiber.Ctx) bool {
	if h.registry == nil {
		c.Status(404).JSON(fiber.Map{"error": "The built-in registry is turned off (DOCKTRINE_BUILTIN_REGISTRY=false)"})
		return false
	}
	return true
}

func canPullRepo(p *middleware.Principal, repo string) bool {
	return p.Can(access.RegistryPull, access.Resource{App: registry.AppOf(repo)})
}

func registryForbidden(c *fiber.Ctx, perm access.Permission, repo string) error {
	c.Locals("audit_permission", string(perm))
	return c.Status(403).JSON(fiber.Map{
		"error":      fmt.Sprintf("You need the %q permission on app %s", perm, registry.AppOf(repo)),
		"permission": perm,
	})
}

// RegistryPush is a recent push, for the summary.
type RegistryPush struct {
	Repo     string `json:"repo"`
	Tag      string `json:"tag"`
	Image    string `json:"image"`
	Digest   string `json:"digest"`
	PushedBy string `json:"pushed_by"`
	PushedAt string `json:"pushed_at"`
}

// GetRegistry godoc
// @Summary Built-in registry overview
// @Description Where the built-in registry is, how to log in, how much space it takes, its repository and tag counts, the latest pushes the caller can see, and where the image scanner stands (scanner). registry_bytes is everything stored; unused_bytes what cleaning up would free now (besides untagged images).
// @Tags registry
// @Produce json
// @Success 200 {object} interface{}
// @Router /registry [get]
func (h *Handler) GetRegistry(c *fiber.Ctx) error {
	cfg := h.deployer.Config()
	out := fiber.Map{
		"enabled":  h.registry != nil,
		"external": cfg.Registry,
		// Where `docktrine deploy` pushes
		"push_to": h.deployer.ImageRegistry(h.registryHost(c)),
	}
	if h.registry == nil {
		return c.JSON(out)
	}
	host := h.registryHost(c)
	out["host"] = host
	out["public_url_set"] = h.registry.Public != ""

	usage, err := h.registry.Store().Usage()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	out["usage"] = usage

	p := middleware.GetPrincipal(c)
	repos, err := h.registry.Store().ListRepositories(func(repo string) bool { return canPullRepo(p, repo) })
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	tags, err := h.db.ListRegistryTags("")
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	recent := []RegistryPush{}
	tagCount := 0
	sort.SliceStable(tags, func(i, j int) bool { return tags[i].UpdatedAt.After(tags[j].UpdatedAt) })
	for _, t := range tags {
		if !canPullRepo(p, t.Repo) {
			continue
		}
		tagCount++
		if len(recent) < 10 {
			recent = append(recent, RegistryPush{
				Repo: t.Repo, Tag: t.Tag, Image: host + "/" + t.Repo + ":" + t.Tag, Digest: t.Digest,
				PushedBy: t.PushedBy, PushedAt: t.UpdatedAt.UTC().Format("2006-01-02T15:04:05Z"),
			})
		}
	}
	out["repositories"] = len(repos)
	out["tags"] = tagCount
	out["recent_pushes"] = recent
	if h.scanner != nil {
		if out["scanner"], err = h.scanner.Status(); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	return c.JSON(out)
}

// ListRegistryRepos godoc
// @Summary List repositories in the built-in registry
// @Description The repositories the caller may pull from, with tag counts, sizes (shared layers counted once) and the latest push
// @Tags registry
// @Produce json
// @Success 200 {array} registry.Repository
// @Router /registry/repos [get]
func (h *Handler) ListRegistryRepos(c *fiber.Ctx) error {
	if !h.needRegistry(c) {
		return nil
	}
	p := middleware.GetPrincipal(c)
	repos, err := h.registry.Store().ListRepositories(func(repo string) bool { return canPullRepo(p, repo) })
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	return c.JSON(repos)
}

// RegistryTag is a tag with where it is in use.
type RegistryTag struct {
	registry.Tag
	// The full image name to deploy or pull
	Image string `json:"image"`
	// Environments running it now, as app/env
	UsedBy []string `json:"used_by"`
	// What scanning found in it; absent with scanning off, or when it isn't
	// an image
	Scan *database.RegistryImageScan `json:"scan,omitempty"`
}

// ListRegistryTags godoc
// @Summary List tags in the built-in registry
// @Description The tags of a repository, or of every repository the caller may pull from without repo: digest, size, platforms, who pushed it and when, which environments run it now, and its vulnerability counts (scan)
// @Tags registry
// @Produce json
// @Param repo query string false "Repository, like shop or shop/worker"
// @Success 200 {array} RegistryTag
// @Failure 403 {object} interface{}
// @Router /registry/tags [get]
func (h *Handler) ListRegistryTags(c *fiber.Ctx) error {
	if !h.needRegistry(c) {
		return nil
	}
	p := middleware.GetPrincipal(c)
	repos := []string{}
	if repo := c.Query("repo"); repo != "" {
		if !registry.ValidRepo(repo) {
			return c.Status(400).JSON(fiber.Map{"error": "invalid repository name"})
		}
		if !canPullRepo(p, repo) {
			return registryForbidden(c, access.RegistryPull, repo)
		}
		repos = append(repos, repo)
	} else {
		all, err := h.registry.Store().Repositories()
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		for _, repo := range all {
			if canPullRepo(p, repo) {
				repos = append(repos, repo)
			}
		}
	}

	envs, err := h.db.CurrentEnvironmentImages()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	scans := map[string]*database.RegistryImageScan{}
	if h.scanner != nil {
		if scans, err = h.db.RegistryImageScans(); err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
	}
	host := h.registryHost(c)
	list := []RegistryTag{}
	for _, repo := range repos {
		tags, err := h.registry.Store().ListTags(repo)
		if err != nil {
			return c.Status(500).JSON(fiber.Map{"error": err.Error()})
		}
		for _, t := range tags {
			list = append(list, RegistryTag{
				Tag:    t,
				Image:  host + "/" + repo + ":" + t.Tag,
				UsedBy: h.usedBy(envs, host, t),
				Scan:   scans[t.Digest],
			})
		}
	}
	if c.Query("repo") == "" {
		sort.SliceStable(list, func(i, j int) bool { return list[i].PushedAt.After(list[j].PushedAt) })
	}
	return c.JSON(list)
}

// usedBy names the environments whose current deployment runs the tag, by
// name or by digest.
func (h *Handler) usedBy(envs []database.EnvironmentImage, host string, t registry.Tag) []string {
	hosts := []string{host, h.registry.Public, "localhost:" + h.registry.Port, "127.0.0.1:" + h.registry.Port}
	out := []string{}
	for _, e := range envs {
		match := false
		if named, err := reference.ParseNormalizedNamed(strings.TrimSpace(e.Image)); err == nil && e.Image != "" {
			domain := reference.Domain(named)
			if (domain == host || h.registry.Serves(domain)) && reference.Path(named) == t.Repo {
				if tagged, ok := named.(reference.Tagged); ok && tagged.Tag() == t.Tag {
					match = true
				}
				if digested, ok := named.(reference.Digested); ok && digested.Digest().String() == t.Digest {
					match = true
				}
			}
		}
		if !match && e.Compose != "" {
			for _, hh := range hosts {
				if hh != "" && strings.Contains(e.Compose, hh+"/"+t.Repo+":"+t.Tag) {
					match = true
					break
				}
			}
		}
		if match {
			out = append(out, e.App+"/"+e.Environment)
		}
	}
	return out
}

// DeleteRegistryTag godoc
// @Summary Delete a tag from the built-in registry
// @Description Removes the tag. The image's space is freed by cleaning up (POST /registry/gc) once nothing else refers to it.
// @Tags registry
// @Produce json
// @Param repo query string true "Repository"
// @Param tag query string true "Tag"
// @Success 200 {object} interface{}
// @Failure 403 {object} interface{}
// @Failure 404 {object} interface{}
// @Router /registry/tags [delete]
func (h *Handler) DeleteRegistryTag(c *fiber.Ctx) error {
	if !h.needRegistry(c) {
		return nil
	}
	repo, tag := c.Query("repo"), c.Query("tag")
	middleware.AuditTarget(c, "image:"+repo+":"+tag)
	if !registry.ValidRepo(repo) || !registry.ValidTag(tag) {
		return c.Status(400).JSON(fiber.Map{"error": "give a repository and a tag"})
	}
	if !middleware.GetPrincipal(c).Can(access.RegistryDelete, access.Resource{App: registry.AppOf(repo)}) {
		return registryForbidden(c, access.RegistryDelete, repo)
	}
	existing, err := h.db.GetRegistryTag(repo, tag)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	if existing == nil {
		return c.Status(404).JSON(fiber.Map{"error": fmt.Sprintf("%s:%s doesn't exist", repo, tag)})
	}
	middleware.AuditDetail(c, "digest", existing.Digest)
	if err := h.registry.Store().DeleteTag(repo, tag); err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	logger.Info(fmt.Sprintf("%s deleted %s:%s", createdBy(c), repo, tag))
	return c.JSON(fiber.Map{"message": fmt.Sprintf("Deleted %s:%s", repo, tag)})
}

// RegistryGC godoc
// @Summary Free unused space in the built-in registry
// @Description Removes layers no image refers to, abandoned uploads, and unless keep_untagged is set, images no tag points to. Images an environment runs by digest, and anything pushed in the last hour, are kept. Needs registry.delete everywhere.
// @Tags registry
// @Produce json
// @Param keep_untagged query bool false "Keep images no tag points to"
// @Success 200 {object} registry.GCResult
// @Router /registry/gc [post]
func (h *Handler) RegistryGC(c *fiber.Ctx) error {
	if !h.needRegistry(c) {
		return nil
	}
	opts := registry.GCOptions{Untagged: !c.QueryBool("keep_untagged"), Keep: map[string]bool{}}
	envs, err := h.db.CurrentEnvironmentImages()
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	for _, e := range envs {
		named, err := reference.ParseNormalizedNamed(strings.TrimSpace(e.Image))
		if err != nil || e.Image == "" {
			continue
		}
		if digested, ok := named.(reference.Digested); ok {
			opts.Keep[reference.Path(named)+"@"+digested.Digest().String()] = true
		}
	}
	result, err := h.registry.Store().GC(opts)
	if err != nil {
		return c.Status(500).JSON(fiber.Map{"error": err.Error()})
	}
	middleware.AuditDetail(c, "freed_bytes", result.Bytes)
	middleware.AuditDetail(c, "manifests", result.Manifests)
	middleware.AuditDetail(c, "blobs", result.Blobs)
	logger.Info(fmt.Sprintf("%s cleaned up the registry: %d bytes freed", createdBy(c), result.Bytes))
	return c.JSON(result)
}
