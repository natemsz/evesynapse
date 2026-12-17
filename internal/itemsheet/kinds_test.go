package itemsheet

import "testing"

// Signature figures wear their own glyph; speed figures keep the
// navigation arrow.
func TestSignatureKindDiffersFromSpeed(t *testing.T) {
	if got := KindForLabel("Signature"); got != KindSignature {
		t.Errorf("KindForLabel(Signature) = %q, want %q", got, KindSignature)
	}
	if got := KindForLabel("Speed"); got != KindNavigation {
		t.Errorf("KindForLabel(Speed) = %q, want %q", got, KindNavigation)
	}
	for _, name := range []string{"signatureRadius", "signatureRadiusBonus", "aoeCloudSize"} {
		if got := KindForAttribute(name); got != KindSignature {
			t.Errorf("KindForAttribute(%s) = %q, want %q", name, got, KindSignature)
		}
	}
	if got := KindForAttributeCategory("signatureRadiusBonus", 21); got != KindSignature {
		t.Errorf("category 21 kind = %q, want %q", got, KindSignature)
	}
}
