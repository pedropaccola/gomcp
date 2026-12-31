package fitness

import (
	"testing"

	"github.com/pedropaccola/gomcp/scripts/devkit"
)

func TestNoGrowthPastALimit(t *testing.T) {
	dir := root(t)
	base, err := devkit.ReadBaseline(dir)
	if err != nil {
		t.Fatal(err)
	}
	now, err := devkit.NewSizes(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, growth := range devkit.GrowthSince(base, now) {
		if growth.Name == "legacy" {
			t.Errorf("v1 grew from %d to %d lines. Put the change in v2. When v1 needs a correction, ask the user for an OK, then set \"legacy\" to %d in %s. Do not run size -update: it changes each row.", growth.Before, growth.Now, growth.Now, devkit.Baseline)
			continue
		}
		t.Errorf("%s grew past its limit, from %d to %d %s. Tell the user. The next task is a subtraction pass (%s/references/subtraction-pass.md). Only the user lets the baseline grow without a pass.", growth.Name, growth.Before, growth.Now, growth.Unit, devkit.Skill)
	}
}
