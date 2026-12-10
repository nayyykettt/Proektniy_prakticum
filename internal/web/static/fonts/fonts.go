// Package fonts provides the Onest subsets used by TeamPulse.
package fonts

import _ "embed"

//go:embed onest-cyr.woff2
var Cyrillic []byte

//go:embed onest-lat.woff2
var Latin []byte
