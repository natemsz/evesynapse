package esi

import "testing"

func TestNumberBoundaries(t *testing.T) {
	if got := FormatInt(-1 << 63); got != "-9,223,372,036,854,775,808" {
		t.Errorf("FormatInt(min) = %q", got)
	}
	if got := FormatISK(-999.999); got != "-1,000.00" {
		t.Errorf("FormatISK(-999.999) = %q", got)
	}
	if got := FormatISK(1e19); got != "10,000,000,000,000,000,000.00" {
		t.Errorf("FormatISK(1e19) = %q", got)
	}
	if got := FormatISK(-0.001); got != "0.00" {
		t.Errorf("FormatISK(-0.001) = %q", got)
	}
}
