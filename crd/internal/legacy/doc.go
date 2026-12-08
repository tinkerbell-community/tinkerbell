// Package legacy holds frozen copies of the fork's v1alpha2 types as they were before the adoption of
// upstream's v1alpha2 (the fork's HEAD 8c090ce5). The storage migration decodes stored objects with them
// and converts the result with pure functions, so it keeps working after the live types change.
//
// The copies keep the struct fields and JSON tags and drop everything else: markers, deepcopy,
// runtime.Object methods and helpers. State keeps its decoding of both names and v0.27 numbers. Types
// whose names collide across the three source packages (tinkerbell, bmc, inventory) carry a BMC or Inv
// prefix outside the tinkerbell package.
package legacy
