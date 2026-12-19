package aws

// SetString sets *v to the value of key, if the request has it.
func (p Params) SetString(key string, v *string) {
	if p.Has(key) {
		*v = p.String(key)
	}
}

// SetInt sets *v to the value of key, if the request has it.
func (p Params) SetInt(key string, v *int) {
	if p.Has(key) {
		*v = p.Int(key, *v)
	}
}

// SetBool sets *v to the value of key, if the request has it.
func (p Params) SetBool(key string, v *bool) {
	if p.Has(key) {
		*v = p.Bool(key, *v)
	}
}

// Unsupported refuses parameters for features Cotton Cloud does not have,
// rather than ignoring them. "false" is the absence of a feature.
func (p Params) Unsupported(service, op string, names ...string) error {
	for _, n := range names {
		if p.Has(n) && p.String(n) != "false" {
			return NotImplemented(service, op+" with "+n)
		}
	}
	return nil
}
