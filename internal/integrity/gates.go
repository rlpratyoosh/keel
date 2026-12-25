package integrity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/rlpratyoosh/keel/internal/gitx"
	"github.com/rlpratyoosh/keel/internal/model"
)

var milestoneHeadingRE = regexp.MustCompile(`^## (m[0-9]+):`)

var requiredGitignoreLines = []string{".workflow/", ".keel.json"}

var permanentlyFrozenFiles = []string{
	"spec.md",
	"architecture.md",
	"plan.md",
	"tests-plan.md",
	"milestones.json",
	"RULES.md",
	"tests-log.md",
}

var milestone0ForbiddenFiles = map[string]bool{
	"spec.md":         true,
	"architecture.md": true,
	"plan.md":         true,
	"tests-plan.md":   true,
	"milestones.json": true,
	"RULES.md":        true,
	"dev-log.md":      true,
	"tests-log.md":    true,
	".keel.json":      true,
}

func CheckHeadingParity(planContent, testsPlanContent string, manifest model.MilestonesManifest) error {
	if len(manifest.Milestones) == 0 {
		return errors.New("milestones manifest must contain at least one milestone")
	}

	wantTests := make([]string, len(manifest.Milestones))
	for i, m := range manifest.Milestones {
		wantID := i + 1
		if m.ID != wantID {
			return fmt.Errorf("milestone index %d has id %d, want %d", i, m.ID, wantID)
		}
		wantTag := fmt.Sprintf("m%d", wantID)
		if m.Tag != wantTag {
			return fmt.Errorf("milestone %d has tag %q, want %q", m.ID, m.Tag, wantTag)
		}
		wantTests[i] = wantTag
	}

	wantPlan := make([]string, 0, len(wantTests)+1)
	wantPlan = append(wantPlan, "m0")
	wantPlan = append(wantPlan, wantTests...)

	gotPlan := extractMilestoneHeadings(planContent)
	if !slices.Equal(gotPlan, wantPlan) {
		return fmt.Errorf("plan.md milestone headings mismatch: got %v, want %v", gotPlan, wantPlan)
	}

	gotTests := extractMilestoneHeadings(testsPlanContent)
	if !slices.Equal(gotTests, wantTests) {
		return fmt.Errorf("tests-plan.md milestone headings mismatch: got %v, want %v", gotTests, wantTests)
	}

	return nil
}

func CheckGitignoreEntries(projectDir string) error {
	path := filepath.Join(projectDir, ".gitignore")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read .gitignore: %w", err)
	}

	normalized := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	for _, req := range requiredGitignoreLines {
		if !slices.Contains(lines, req) {
			return fmt.Errorf(".gitignore missing required exact line %q", req)
		}
	}
	return nil
}

func CheckReadOnlyClean(entries []gitx.StatusEntry) error {
	for _, entry := range entries {
		if isWorkflowPath(entry.Path) && (entry.OrigPath == "" || isWorkflowPath(entry.OrigPath)) {
			continue
		}
		return fmt.Errorf("read-only stage mutated path %q (%s)", entry.Path, entry.XY)
	}
	return nil
}

func CheckAllowedPaths(entries []gitx.StatusEntry, allowed map[string]bool) error {
	for _, entry := range entries {
		if !allowed[entry.Path] {
			return fmt.Errorf("disallowed path mutated: %q (%s)", entry.Path, entry.XY)
		}
		if entry.OrigPath != "" && !allowed[entry.OrigPath] {
			return fmt.Errorf("disallowed source path mutated: %q (%s)", entry.OrigPath, entry.XY)
		}
	}
	return nil
}

func CheckMilestone0Paths(entries []gitx.StatusEntry) error {
	for _, entry := range entries {
		for _, p := range entryPaths(entry) {
			if milestone0ForbiddenFiles[p] || isWorkflowPath(p) {
				return fmt.Errorf("milestone_0 mutated forbidden path %q (%s)", p, entry.XY)
			}
		}
	}
	return nil
}

func CheckTestMilestonePaths(entries []gitx.StatusEntry) ([]string, error) {
	newFiles := make([]string, 0, len(entries))
	for _, entry := range entries {
		for _, p := range entryPaths(entry) {
			if !isTestsPath(p) {
				return nil, fmt.Errorf("test milestone touched path outside tests/: %q (%s)", p, entry.XY)
			}
		}
		if entry.XY != "??" {
			return nil, fmt.Errorf("test milestone modified existing tracked file %q (%s)", entry.Path, entry.XY)
		}
		newFiles = append(newFiles, entry.Path)
	}
	slices.Sort(newFiles)
	return newFiles, nil
}

func CheckDualBaselineImmutability(ctx context.Context, repo *gitx.Repo, testsLockSHA, headSHA string, entries []gitx.StatusEntry) error {
	for _, entry := range entries {
		for _, p := range entryPaths(entry) {
			if isTestsPath(p) || milestone0ForbiddenFiles[p] || isWorkflowPath(p) {
				return fmt.Errorf("implementation stage mutated forbidden path %q (%s)", p, entry.XY)
			}
		}
	}

	frozenTargets := make([]string, 0, len(permanentlyFrozenFiles)+1)
	frozenTargets = append(frozenTargets, "tests")
	frozenTargets = append(frozenTargets, permanentlyFrozenFiles...)

	for _, rev := range []string{testsLockSHA, headSHA} {
		if rev == "" {
			continue
		}
		changed, err := repo.DiffNames(ctx, rev, frozenTargets)
		if err != nil {
			return fmt.Errorf("check frozen paths against %s: %w", rev, err)
		}
		if len(changed) > 0 {
			return fmt.Errorf("frozen path modified relative to %s: %s", rev, strings.Join(changed, ", "))
		}
	}

	if headSHA != "" {
		changed, err := repo.DiffNames(ctx, headSHA, []string{"dev-log.md"})
		if err != nil {
			return fmt.Errorf("check dev-log.md against %s: %w", headSHA, err)
		}
		if len(changed) > 0 {
			return fmt.Errorf("dev-log.md modified relative to %s", headSHA)
		}
	}

	return nil
}

func extractMilestoneHeadings(content string) []string {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	var tags []string
	for _, line := range lines {
		match := milestoneHeadingRE.FindStringSubmatch(line)
		if len(match) == 2 {
			tags = append(tags, match[1])
		}
	}
	return tags
}

func isWorkflowPath(path string) bool {
	return path == ".workflow" || strings.HasPrefix(path, ".workflow/")
}

func isTestsPath(path string) bool {
	return path == "tests" || strings.HasPrefix(path, "tests/")
}

func entryPaths(entry gitx.StatusEntry) []string {
	if entry.OrigPath != "" {
		return []string{entry.Path, entry.OrigPath}
	}
	return []string{entry.Path}
}
