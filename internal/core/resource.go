package core

import "time"

type Resource struct {
	URN    string
	Type   string
	ID     string
	Name   string
	Region string

	Spec    map[string]any
	Status  map[string]any
	Outputs map[string]any

	Tags      map[string]string
	CreatedAt time.Time
	UpdatedAt time.Time

	ProviderID   map[string]string
	ProviderARN  map[string]string
	ProviderMeta map[string]any
}
