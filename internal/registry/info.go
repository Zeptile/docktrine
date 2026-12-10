package registry

import (
	"sort"
	"time"
)

// Repository sums up a repository for people.
type Repository struct {
	Name string `json:"name"`
	// The app its name puts it in, for access
	App  string `json:"app"`
	Tags int    `json:"tags"`
	// Distinct content of everything in it, shared layers counted once
	Size     int64      `json:"size"`
	PushedAt *time.Time `json:"pushed_at,omitempty"`
	PushedBy string     `json:"pushed_by,omitempty"`
}

// Tag describes a tag for people.
type Tag struct {
	Repo      string `json:"repo"`
	Tag       string `json:"tag"`
	Digest    string `json:"digest"`
	MediaType string `json:"media_type"`
	// A list of images for several platforms
	Index bool `json:"index"`
	// The image and everything it is made of
	Size      int64     `json:"size"`
	Platforms []string  `json:"platforms"`
	PushedAt  time.Time `json:"pushed_at"`
	PushedBy  string    `json:"pushed_by"`
}

// ListRepositories sums up every repository the filter lets through.
func (s *Store) ListRepositories(visible func(repo string) bool) ([]Repository, error) {
	names, err := s.db.ListRegistryRepositories()
	if err != nil {
		return nil, err
	}
	tags, err := s.db.ListRegistryTags("")
	if err != nil {
		return nil, err
	}
	list := []Repository{}
	for _, name := range names {
		if visible != nil && !visible(name) {
			continue
		}
		r := Repository{Name: name, App: AppOf(name)}
		for _, t := range tags {
			if t.Repo != name {
				continue
			}
			r.Tags++
			if r.PushedAt == nil || t.UpdatedAt.After(*r.PushedAt) {
				at := t.UpdatedAt
				r.PushedAt, r.PushedBy = &at, t.PushedBy
			}
		}
		sizes, err := s.db.RegistryRepoBlobSizes(name)
		if err != nil {
			return nil, err
		}
		for _, n := range sizes {
			r.Size += n
		}
		list = append(list, r)
	}
	return list, nil
}

// ListTags describes a repository's tags, most recently pushed first.
func (s *Store) ListTags(repo string) ([]Tag, error) {
	tags, err := s.db.ListRegistryTags(repo)
	if err != nil {
		return nil, err
	}
	list := []Tag{}
	for _, t := range tags {
		m, err := s.db.GetRegistryManifest(repo, t.Digest)
		if err != nil {
			return nil, err
		}
		if m == nil {
			continue
		}
		list = append(list, Tag{
			Repo: repo, Tag: t.Tag, Digest: m.Digest, MediaType: m.MediaType,
			Index: m.MediaType == MediaTypeOCIIndex || m.MediaType == MediaTypeDockerList,
			Size:  m.TotalSize, Platforms: m.Platforms, PushedAt: t.UpdatedAt, PushedBy: t.PushedBy,
		})
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].PushedAt.After(list[j].PushedAt) })
	return list, nil
}

// DeleteTag removes a tag. The image stays, by digest, until garbage
// collection removes untagged images.
func (s *Store) DeleteTag(repo, tag string) error {
	return s.DeleteManifest(repo, tag)
}
