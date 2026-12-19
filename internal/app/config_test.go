package app

import "testing"

func TestMalformedEnvIsAnError(t *testing.T) {
	t.Setenv("COTTON_S3_PORT", "45x67")
	if _, err := ParseFlags("serve", nil); err == nil {
		t.Error("COTTON_S3_PORT=45x67 accepted")
	}
	t.Setenv("COTTON_S3_PORT", "4567")
	t.Setenv("COTTON_MEMORY_SCALE", "half")
	if _, err := ParseFlags("serve", nil); err == nil {
		t.Error("COTTON_MEMORY_SCALE=half accepted")
	}
	t.Setenv("COTTON_MEMORY_SCALE", "0.25")
	c, err := ParseFlags("serve", nil)
	if err != nil || c.S3Port != 4567 || c.MemoryScale != 0.25 {
		t.Errorf("%+v %v", c, err)
	}
}

func TestListenIsLoopback(t *testing.T) {
	for addr, ok := range map[string]bool{
		"127.0.0.1:4566": true, "localhost:4566": true, "[::1]:4566": true,
		"0.0.0.0:4566": false, ":4566": false, "192.168.1.2:4566": false, "example.com:4566": false,
	} {
		if err := loopback(addr); (err == nil) != ok {
			t.Errorf("loopback(%q) = %v", addr, err)
		}
	}
}
