package linker

import (
	"fmt"
	"html"
	"maps"
	"net/url"
	"strconv"
	"strings"

	"github.com/r59q/forge-tools/forge-context/library/contextmap"
)

func buildResolvedTarget(target Target, canonicalURI string, req Request) (ResolvedTarget, error) {
	destination, err := resolveDestination(target, canonicalURI, req.DestinationMode, req.URLTemplates)
	if err != nil {
		return ResolvedTarget{}, err
	}
	return ResolvedTarget{
		ID:          target.ID,
		URI:         canonicalURI,
		Destination: destination,
		Title:       target.Title,
		WebURL:      target.WebURL,
		Connection:  target.Connection,
		Forge:       target.Forge,
		Repository:  target.Repository,
		Checkout:    target.Checkout,
		Metadata:    maps.Clone(target.Metadata),
	}, nil
}

func resolveDestination(
	target Target,
	canonicalURI string,
	mode DestinationMode,
	templates map[contextmap.NodeKind]string,
) (string, error) {
	switch mode {
	case DestinationCanonical:
		return canonicalURI, nil
	case DestinationWebURL:
		if target.WebURL != "" {
			return target.WebURL, nil
		}
		return canonicalURI, nil
	case DestinationTemplate:
		if tmpl, ok := templates[target.ID.Kind]; ok && tmpl != "" {
			return expandURLTemplate(tmpl, target, canonicalURI), nil
		}
		if target.WebURL != "" {
			return target.WebURL, nil
		}
		return canonicalURI, nil
	default:
		return "", fmt.Errorf("unknown destination mode %q: %w", mode, ErrInvalid)
	}
}

func expandURLTemplate(tmpl string, target Target, canonicalURI string) string {
	repo := target.Repository
	if repo == "" {
		repo = target.ID.Repository
	}
	replacer := strings.NewReplacer(
		"{uri}", canonicalURI,
		"{kind}", string(target.ID.Kind),
		"{repository}", repo,
		"{repositoryEscaped}", url.PathEscape(repo),
		"{path}", target.ID.Path,
		"{ref}", target.ID.Ref,
		"{refEscaped}", url.PathEscape(target.ID.Ref),
		"{concept}", target.ID.Concept,
		"{conceptEscaped}", url.PathEscape(target.ID.Concept),
		"{startLine}", strconv.Itoa(target.ID.Lines.Start),
		"{endLine}", strconv.Itoa(target.ID.Lines.End),
		"{connection}", target.Connection,
		"{webUrl}", target.WebURL,
		"{title}", target.Title,
	)
	return replacer.Replace(tmpl)
}

func renderText(text string, annotations []Annotation, req Request) (string, error) {
	if req.OutputFormat == FormatAnnotationsOnly {
		return "", nil
	}

	var out strings.Builder
	out.Grow(len(text))
	cursor := 0

	for _, ann := range annotations {
		if ann.Status != StatusResolved || ann.Target == nil {
			continue
		}
		writeGap(&out, text[cursor:ann.Span.ByteStart], req.OutputFormat)
		formatted, err := formatResolvedAnnotation(ann, req)
		if err != nil {
			return "", err
		}
		out.WriteString(formatted)
		cursor = ann.Span.ByteEnd
	}
	writeGap(&out, text[cursor:], req.OutputFormat)
	return out.String(), nil
}

func writeGap(out *strings.Builder, gap string, format OutputFormat) {
	if format == FormatHTML {
		out.WriteString(html.EscapeString(gap))
		return
	}
	out.WriteString(gap)
}

func formatResolvedAnnotation(ann Annotation, req Request) (string, error) {
	if req.RenderLink != nil {
		return req.RenderLink(ann)
	}
	switch req.OutputFormat {
	case FormatMarkdown:
		return formatMarkdownLink(ann), nil
	case FormatWikilink:
		return formatWikilink(ann), nil
	case FormatHTML:
		return formatHTMLLink(ann), nil
	case FormatTemplate:
		return expandLinkTemplate(req.LinkTemplate, ann), nil
	default:
		return "", fmt.Errorf("unknown output format %q: %w", req.OutputFormat, ErrInvalid)
	}
}

func formatMarkdownLink(ann Annotation) string {
	dest := escapeMarkdownDestination(ann.Target.Destination)
	if ann.InlineCode {
		return "[`" + ann.DisplayText + "`](" + dest + ")"
	}
	return "[" + escapeMarkdownLabel(ann.DisplayText) + "](" + dest + ")"
}

func formatWikilink(ann Annotation) string {
	dest := ann.Target.Destination
	if ann.InlineCode {
		return "[[" + dest + "|`" + ann.DisplayText + "`]]"
	}
	if ann.DisplayText == dest {
		return "[[" + dest + "]]"
	}
	return "[[" + dest + "|" + ann.DisplayText + "]]"
}

func formatHTMLLink(ann Annotation) string {
	href := html.EscapeString(ann.Target.Destination)
	uri := html.EscapeString(ann.Target.URI)
	kind := html.EscapeString(string(ann.Target.ID.Kind))
	body := html.EscapeString(ann.DisplayText)
	if ann.InlineCode {
		body = "<code>" + body + "</code>"
	}
	return `<a href="` + href + `" data-forge-uri="` + uri + `" data-forge-kind="` + kind + `">` + body + `</a>`
}

func expandLinkTemplate(tmpl string, ann Annotation) string {
	replacer := strings.NewReplacer(
		"{text}", ann.DisplayText,
		"{matched}", ann.MatchedText,
		"{destination}", ann.Target.Destination,
		"{uri}", ann.Target.URI,
		"{kind}", string(ann.Target.ID.Kind),
		"{title}", ann.Target.Title,
		"{webUrl}", ann.Target.WebURL,
	)
	return replacer.Replace(tmpl)
}

func escapeMarkdownLabel(label string) string {
	if !strings.ContainsAny(label, "[]") {
		return label
	}
	replacer := strings.NewReplacer("[", `\[`, "]", `\]`)
	return replacer.Replace(label)
}

func escapeMarkdownDestination(dest string) string {
	if !strings.ContainsAny(dest, "() \t\r\n") {
		return dest
	}
	return "<" + dest + ">"
}
