package agent

const maxStructTagWarnings = 8

type structFieldInfo struct {
	name     string
	jsonTag  string
	line     int
	exported bool
	hasTag   bool
}
