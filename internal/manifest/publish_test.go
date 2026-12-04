package manifest

import (
	"reflect"
	"testing"
)

func TestParsePublish(t *testing.T) {
	got, err := ParsePublish([]string{"8080:80", "127.0.0.1:5432:5432", "8080:53/udp"})
	if err != nil {
		t.Fatal(err)
	}
	want := []PortMapping{
		{Host: 8080, Container: 80, Protocol: "tcp"},
		{Address: "127.0.0.1", Host: 5432, Container: 5432, Protocol: "tcp"},
		{Host: 8080, Container: 53, Protocol: "udp"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("got %+v", got)
	}

	for _, bad := range [][]string{
		{"80"}, {"0:80"}, {"80:70000"}, {"a:80"}, {"80:80/sctp"}, {"localhost:80:80"},
		{"8080:80", "8080:81"}, {"127.0.0.1:8080:80", "8080:81"},
	} {
		if _, err := ParsePublish(bad); err == nil {
			t.Errorf("%v should be rejected", bad)
		}
	}
}

func TestPublishValidation(t *testing.T) {
	spec := Spec{App: "a", Environment: "dev", Image: "nginx", Publish: []string{"8080:80"}}
	if err := spec.Validate(); err != nil {
		t.Fatal(err)
	}
	spec.Preview = true
	if spec.Validate() == nil {
		t.Error("previews shouldn't publish ports")
	}
	spec = Spec{App: "a", Environment: "dev", Compose: "services: {}", Publish: []string{"8080:80"}}
	if spec.Validate() == nil {
		t.Error("compose apps need expose.service to publish ports")
	}
}
