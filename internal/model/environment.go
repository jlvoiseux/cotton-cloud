package model

// KindEnvironment records whether an environment is stopped. An
// environment is everything tagged with its name (Env); stopping it stops
// its clusters and databases, keeping their state, to free memory.
const KindEnvironment = "environment"

type EnvironmentSpec struct {
	Stopped bool `json:"stopped"`
}

// Env is the environment an object belongs to: its "env" or "Environment"
// tag, as default_tags set it. "" when untagged.
func Env(tags map[string]string) string {
	for _, k := range []string{"env", "Environment", "environment"} {
		if v := tags[k]; v != "" {
			return v
		}
	}
	return ""
}
