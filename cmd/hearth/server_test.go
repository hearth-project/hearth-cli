package main

import "testing"

func TestServerCmdDefaultDeviceDays(t *testing.T) {
	t.Setenv("HEARTH_DEVICE_DAYS", "")
	c := serverCmd()
	f := c.Flags().Lookup("device-days")
	if f == nil {
		t.Fatal("missing --device-days flag")
	}
	if f.DefValue != "1" {
		t.Fatalf("--device-days default = %q, want %q", f.DefValue, "1")
	}

	t.Setenv("HEARTH_DEVICE_DAYS", "3")
	c2 := serverCmd()
	if got := c2.Flags().Lookup("device-days").DefValue; got != "3" {
		t.Fatalf("--device-days with HEARTH_DEVICE_DAYS=3: default = %q, want %q", got, "3")
	}
}
