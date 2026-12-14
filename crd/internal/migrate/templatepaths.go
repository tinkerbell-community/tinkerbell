package migrate

import "github.com/tinkerbell/tinkerbell/api/conversion"

// RewriteTemplatePaths is conversion.RewriteTemplatePaths, reporting what it cannot rewrite as Lossy.
func RewriteTemplatePaths(text string) (string, []Lossy, error) {
	out, problems, err := conversion.RewriteTemplatePaths(text)
	var lost []Lossy
	for _, p := range problems {
		lost = append(lost, Lossy{Path: p.Path, Reason: p.Reason})
	}
	return out, lost, err //nolint:wrapcheck // the conversion error is the error
}

// IsTemplate is conversion.IsTemplate.
func IsTemplate(text string) bool { return conversion.IsTemplate(text) }
