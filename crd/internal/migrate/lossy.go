// Package migrate turns objects stored in the fork's earlier v1alpha2 shape (package legacy) into upstream's
// v1alpha2 shape. The functions are pure: they use no client and no clock, so the storage migration can
// run them on every stored object, show what each would lose, and decide.
package migrate

import "fmt"

// Lossy is a value of the stored object that has no home in upstream's shape, or whose home would change
// what it means. The migration refuses to write an object that has any, unless the operator allows it
// (D3). Path names the field of the stored object; Reason says what happens to it.
type Lossy struct {
	Path   string
	Reason string
}

func (l Lossy) String() string { return l.Path + ": " + l.Reason }

// lossy collects the Lossy values of one migration.
type lossy []Lossy

func (l *lossy) addf(path, format string, args ...any) {
	*l = append(*l, Lossy{Path: path, Reason: fmt.Sprintf(format, args...)})
}

func ptr[T any](v T) *T { return &v }
