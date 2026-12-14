package skills

import (
	"strings"
	"testing"
)

func TestWorkbenchSkillEmbedded(t *testing.T) {
	if !strings.HasPrefix(Workbench, "---\nname: workbench\n") {
		t.Fatalf("embedded SKILL.md has no frontmatter: %.40q", Workbench)
	}
}
