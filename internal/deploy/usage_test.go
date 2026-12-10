package deploy

import "testing"

func TestParseUsage(t *testing.T) {
	out := `cpu  1000 0 500 8000 500 0 0 0 0 0
cpu  1300 0 600 8550 550 0 0 0 0 0
3.02 2.10 1.50 2/812 41234
MemTotal:       32768000 kB
MemAvailable:   11468800 kB
/dev/sda1 209715200 109051904 100663296 52% /data`
	u, err := parseUsage(out)
	if err != nil {
		t.Fatal(err)
	}
	// busy 400 of 1000
	if u.CPUPercent != 40 || u.Load1 != 3.02 {
		t.Errorf("cpu %v load %v", u.CPUPercent, u.Load1)
	}
	if u.MemPercent() != 65 || u.DiskUsed != 109051904*1024 || u.DiskPercent() != 52 {
		t.Errorf("memory %v disk %v %v", u.MemPercent(), u.DiskUsed, u.DiskPercent())
	}
	if _, err := parseUsage("sh: df: not found"); err == nil {
		t.Error("garbage parsed")
	}
}
