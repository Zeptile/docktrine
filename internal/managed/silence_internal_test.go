package managed

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func TestSilence(t *testing.T) {
	for in, want := range map[error]string{
		errors.New("error during connect: Head \"http://docker.ssh/_ping\": ssh: Connection timed out during banner exchange\nConnection to UNKNOWN port 65535 timed out"): "Connection timed out during banner exchange",
		fmt.Errorf("Get \"http://docker.ssh/v1.51/containers/x/json\": %w", context.DeadlineExceeded):                                                                      "it takes too long",
		errors.New("Get \"http://docker.ssh/v1.51/containers/x/json\": context deadline exceeded"):                                                                         "it takes too long",
		errors.New("the database system is starting up\n"):                                                                                                                 "the database system is starting up",
	} {
		if got := silence(in); got != want {
			t.Errorf("silence(%v) = %q, want %q", in, got, want)
		}
	}
}
