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

// A resistance wears its damage type, however the attribute spells it.
func TestResistancesWearTheirDamageType(t *testing.T) {
	for name, want := range map[string]string{
		"emDamageResistanceBonus": KindEM, "passiveThermicDamageResistanceBonus": KindThermal,
		"kineticDamageResonanceMultiplier": KindKinetic, "hullExplosiveDamageResonance": KindExplosive,
	} {
		if got := KindForAttribute(name); got != want {
			t.Errorf("KindForAttribute(%s) = %q, want %q", name, got, want)
		}
	}
}

// Missile figures resolve to the missile kind through the shared
// label and attribute tables, so every surface that renders a kind
// draws the same glyph.
func TestMissileKindFromLabelsAndAttributes(t *testing.T) {
	for _, label := range []string{"Missiles", "Missile DPS", "Missile volley", "Missile range", "Missile Damage Bonus", "Siege Missile Damage"} {
		if got := KindForLabel(label); got != KindMissile {
			t.Errorf("KindForLabel(%s) = %q, want %q", label, got, KindMissile)
		}
	}
	for _, name := range []string{"missileDamageMultiplier", "missileEMDmgBonus", "missileExplosiveDmgBonus", "missileKineticDmgBonus2", "missileThermalDmgBonus"} {
		if got := KindForAttribute(name); got != KindMissile {
			t.Errorf("KindForAttribute(%s) = %q, want %q", name, got, KindMissile)
		}
	}
}
