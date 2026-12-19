package createpr

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/r59q/forge-tools/forge-code/library/code"
	"github.com/r59q/forge-tools/forge-flows/library/internal/textclean"
	"github.com/r59q/forge-tools/forge-flows/library/stage"
)

const (
	maxTitleBytes         = 200
	maxListedChangedFiles = 50
	maxEvidenceItemBytes  = 4096
	descriptionCutoffLine = "\n... [truncated]"
)

func renderTitle(req stage.CreatePRRequest) (string, error) {
	raw := strings.TrimSpace(req.Config.Title)
	if raw == "" {
		raw = firstNonEmptyLine(req.Fix.Summary)
	}

	title := textclean.Inline(raw)
	title = textclean.TruncateUTF8(title, maxTitleBytes)
	title = strings.TrimSpace(title)
	if title == "" {
		return "", fmt.Errorf("%w: pull request title is empty after sanitization", ErrInvalid)
	}

	return title, nil
}

func renderCommitMessage(req stage.CreatePRRequest, res resolvedRequest, ext ExtractedFix, title string) string {
	body := strings.TrimSpace(textclean.Multiline(ext.CommitMessage))
	if body == "" {
		summary := strings.TrimSpace(textclean.Multiline(req.Fix.Summary))
		if summary != "" && summary != title {
			body = title + "\n\n" + summary
		} else {
			body = title
		}
	}

	var b strings.Builder
	b.WriteString(body)
	b.WriteString("\n\n")
	fmt.Fprintf(&b, "Forge-Flows-Run: %s\n", textclean.Inline(req.Run.ID))
	fmt.Fprintf(&b, "Forge-Flows-Blueprint: %s\n", textclean.Inline(req.Run.BlueprintID))
	fmt.Fprintf(&b, "Forge-Flows-Stage: %s\n", textclean.Inline(req.NodeID))
	fmt.Fprintf(&b, "Forge-Flows-Sandbox: %s\n", textclean.Inline(req.Fix.SandboxID))
	fmt.Fprintf(&b, "Forge-Flows-Fix-Commit: %s", res.fixHeadCommit)

	return b.String()
}

func (s *Stage) resolveSignatures(req stage.CreatePRRequest, ext ExtractedFix) (author, committer code.Signature) {
	author = ext.Author
	if author == (code.Signature{}) {
		author = s.author
	}
	if author.When.IsZero() {
		author.When = s.deterministicTimestamp(req)
	} else {
		author.When = author.When.UTC()
	}

	committer = s.committer
	switch {
	case committer == (code.Signature{}):
		committer = author
	case committer.When.IsZero():
		committer.When = author.When
	default:
		committer.When = committer.When.UTC()
	}

	return author, committer
}

func (s *Stage) deterministicTimestamp(req stage.CreatePRRequest) time.Time {
	if !req.Run.StartedAt.IsZero() {
		return req.Run.StartedAt.UTC()
	}
	if req.Trigger != nil && !req.Trigger.OccurredAt.IsZero() {
		return req.Trigger.OccurredAt.UTC()
	}

	return s.now().UTC()
}

func renderDescription(
	req stage.CreatePRRequest,
	res resolvedRequest,
	changedPaths []string,
	maxBytes int,
) string {
	var b strings.Builder

	if desc := strings.TrimSpace(textclean.Multiline(req.Config.Description)); desc != "" {
		b.WriteString(desc)
		b.WriteString("\n\n")
	}

	b.WriteString("## Fix summary\n\n")
	b.WriteString(strings.TrimSpace(textclean.Multiline(req.Fix.Summary)))
	b.WriteString("\n\n")

	writeRunMetadata(&b, req, res)
	writeChangedFiles(&b, changedPaths)

	if req.Config.IncludeEvidence {
		writeEvidenceSection(&b, collectEvidence(req))
	}

	out := strings.TrimSpace(b.String())
	if maxBytes > 0 && len(out) > maxBytes {
		cut := max(0, maxBytes-len(descriptionCutoffLine))
		out = strings.TrimRight(textclean.TruncateUTF8(out, cut), " \t\n") + descriptionCutoffLine
	}

	return out
}

func writeRunMetadata(b *strings.Builder, req stage.CreatePRRequest, res resolvedRequest) {
	b.WriteString("## Flow context\n\n")
	fmt.Fprintf(b, "- Run: `%s` (blueprint `%s`, stage `%s`)\n",
		textclean.Inline(req.Run.ID), textclean.Inline(req.Run.BlueprintID), textclean.Inline(req.NodeID))
	fmt.Fprintf(b, "- Base commit: `%s`\n", res.baseCommit)
	fmt.Fprintf(b, "- Target branch: `%s`\n", res.targetBranch)
	fmt.Fprintf(b, "- Source branch: `%s`\n", res.sourceBranch)
	if req.Trigger != nil && req.Trigger.Pipeline != nil {
		writePipelineRef(b, *req.Trigger.Pipeline)
	}
	b.WriteByte('\n')
}

func writePipelineRef(b *strings.Builder, p stage.PipelineContext) {
	label := textclean.Inline(firstNonEmpty(p.Name, p.ID))
	if safeURL := textclean.SafeWebURL(p.WebURL); safeURL != "" {
		fmt.Fprintf(b, "- Triggering pipeline: [%s](%s) (`%s`, result `%s`)\n",
			label, safeURL, textclean.Inline(p.ID), textclean.Inline(p.Result))
		return
	}

	fmt.Fprintf(b, "- Triggering pipeline: `%s` (id `%s`, result `%s`)\n",
		label, textclean.Inline(p.ID), textclean.Inline(p.Result))
}

func writeChangedFiles(b *strings.Builder, paths []string) {
	if len(paths) == 0 {
		return
	}

	sorted := slices.Clone(paths)
	slices.Sort(sorted)
	sorted = slices.Compact(sorted)

	b.WriteString("## Changed files\n\n")
	limit := min(len(sorted), maxListedChangedFiles)
	for _, p := range sorted[:limit] {
		fmt.Fprintf(b, "- `%s`\n", textclean.Inline(p))
	}
	if len(sorted) > limit {
		fmt.Fprintf(b, "- ... and %d more\n", len(sorted)-limit)
	}
	b.WriteByte('\n')
}

func writeEvidenceSection(b *strings.Builder, evidence []stage.Evidence) {
	if len(evidence) == 0 {
		return
	}

	b.WriteString("## Evidence\n\n")
	for _, ev := range evidence {
		writeEvidenceEntry(b, ev)
	}
}

func writeEvidenceEntry(b *strings.Builder, ev stage.Evidence) {
	fmt.Fprintf(b, "- **%s** (`%s`)", textclean.Inline(ev.Title), textclean.Inline(string(ev.Kind)))
	if ev.SourceNode != "" || ev.SourcePort != "" {
		fmt.Fprintf(b, " from `%s.%s`", textclean.Inline(ev.SourceNode), textclean.Inline(ev.SourcePort))
	}
	if ev.Commit != "" {
		fmt.Fprintf(b, " at `%s`", textclean.Inline(ev.Commit))
	}
	if safeURL := textclean.SafeWebURL(ev.URI); safeURL != "" {
		fmt.Fprintf(b, " ([link](%s))", safeURL)
	}
	if ev.Truncated {
		b.WriteString(" *(truncated)*")
	}
	b.WriteByte('\n')

	if summary := strings.TrimSpace(textclean.Multiline(ev.Summary)); summary != "" {
		if len(summary) > maxEvidenceItemBytes {
			summary = strings.TrimRight(textclean.TruncateUTF8(summary, maxEvidenceItemBytes), " \t\n") + "\n... [truncated]"
		}
		for line := range strings.SplitSeq(summary, "\n") {
			b.WriteString("  > ")
			b.WriteString(line)
			b.WriteByte('\n')
		}
	}
}

func collectEvidence(req stage.CreatePRRequest) []stage.Evidence {
	var out []stage.Evidence
	seen := make(map[stage.Evidence]bool)
	add := func(list []stage.Evidence) {
		for _, ev := range list {
			if seen[ev] {
				continue
			}
			seen[ev] = true
			out = append(out, ev)
		}
	}

	add(req.Evidence)
	if req.Trigger != nil {
		add(req.Trigger.Evidence)
	}
	add(req.Fix.Evidence)

	return out
}

func firstNonEmptyLine(s string) string {
	for line := range strings.SplitSeq(strings.ReplaceAll(s, "\r\n", "\n"), "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}

	return ""
}

func firstNonEmpty(values ...string) string {
	for _, v := range values {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}

	return ""
}
