package docker

import (
	"slices"
	"testing"
)

func TestReservedLabels(t *testing.T) {
	image := map[string]string{
		"traefik.enable": "true", "Traefik.http.routers.x.rule": "Host(`a`)", "docktrine.app": "shop",
		"org.opencontainers.image.title": "x", "com.docker.compose.project": "ci", "traefikish": "y",
	}
	// What the container sets itself wins over the image's
	got := ReservedLabels(image, map[string]string{"docktrine.app": "mine"})
	if want := []string{"Traefik.http.routers.x.rule", "traefik.enable"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if got := ReservedLabels(map[string]string{"maintainer": "me"}, nil); len(got) != 0 {
		t.Errorf("harmless labels refused: %v", got)
	}
}
