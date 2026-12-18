package eks

import "net/http"

// nodegroupRoutes registers the node group routes (added with node groups).
func (s *service) nodegroupRoutes(route func(string, int, func(*http.Request) (any, error))) {}
