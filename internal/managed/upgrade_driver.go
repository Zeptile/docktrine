package managed

// UpgradeDriver is what an engine knows of its minor versions, which run on
// the same data. All pure.
type UpgradeDriver interface {
	// Repository is where its images are
	Repository() string
	// Minor is the whole version of an image, by its tag
	Minor(image string) string
	// Newest finds, among images, the newest minor version that the data of
	// one can go on with, or "". Elsewhere is one that is newer still, but
	// built on another system release, where the data may sort differently
	Newest(image string, images []string) (same, elsewhere string)
	// CheckMinor says why an image's data can't go on with a version, if it's
	// another major one, an older one, or none at all
	CheckMinor(image, version string) error
	// ReleaseNotes is where to read what changed in a version
	ReleaseNotes(version string) string
}
