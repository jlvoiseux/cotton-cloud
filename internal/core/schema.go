package core

import (
	"fmt"
)

// RuntimeHook is the interface for runtime operations called from schema hooks.
// When no runtime is configured, a no-op implementation is used.
type RuntimeHook interface {
	CreateNetwork(r *Resource) error
	DeleteNetwork(r *Resource) error
	StartService(r *Resource, s ResourceStore) error
	ReconcileService(r *Resource, s ResourceStore) error
	StopService(r *Resource, s ResourceStore) error
	CreateLoadBalancer(r *Resource, s ResourceStore) error
	DeleteLoadBalancer(r *Resource) error
	ConfigureListener(r *Resource, s ResourceStore) error
	CreateTable(r *Resource) error
	DeleteTable(r *Resource) error
}

type FieldDef struct {
	Name       string
	Type       string // "string", "int", "bool", "[]string", "[]map", "map", "ref", "[]ref"
	Required   bool
	Default    any
	RefType    string // target resource type for "ref" and "[]ref"
	Validators []func(any) error
}

type ResourceSchema struct {
	Type           string
	IDPrefix       string
	SpecFields     []FieldDef
	StatusDefaults map[string]any
	ComputeOutputs func(r *Resource, s ResourceStore)
	OnCreate       func(r *Resource, s ResourceStore) error
	OnDelete       func(r *Resource, s ResourceStore) error
}

// ResourceStore is the interface used by schema hooks to interact with the store.
// Implemented by *Store.
type ResourceStore interface {
	Create(resType, name string, spec map[string]any) (*Resource, error)
	Get(urn string) (*Resource, error)
	GetByProviderID(provider, id string) (*Resource, error)
	List(resType string) []*Resource
	Update(urn string, spec map[string]any) (*Resource, error)
	Delete(urn string) error
	IncrementCounter(key string) int
	GetCounter(key string) int
	Runtime() RuntimeHook
}

type SchemaRegistry struct {
	schemas map[string]*ResourceSchema
}

func NewSchemaRegistry() *SchemaRegistry {
	return &SchemaRegistry{
		schemas: make(map[string]*ResourceSchema),
	}
}

func (sr *SchemaRegistry) Register(schema *ResourceSchema) {
	sr.schemas[schema.Type] = schema
}

func (sr *SchemaRegistry) Get(resType string) *ResourceSchema {
	return sr.schemas[resType]
}

func (sr *SchemaRegistry) Types() []string {
	types := make([]string, 0, len(sr.schemas))
	for t := range sr.schemas {
		types = append(types, t)
	}
	return types
}

func (sr *SchemaRegistry) ValidateSpec(resType string, spec map[string]any) error {
	schema := sr.schemas[resType]
	if schema == nil {
		return fmt.Errorf("unknown resource type: %s", resType)
	}

	for _, field := range schema.SpecFields {
		val, exists := spec[field.Name]

		if field.Required && !exists {
			return &InvalidParameterError{
				Field:   field.Name,
				Message: "required field missing",
			}
		}

		if !exists {
			continue
		}

		if err := validateFieldType(field, val); err != nil {
			return err
		}

		for _, validator := range field.Validators {
			if err := validator(val); err != nil {
				return &InvalidParameterError{
					Field:   field.Name,
					Message: err.Error(),
				}
			}
		}
	}

	return nil
}

func validateFieldType(field FieldDef, val any) error {
	switch field.Type {
	case "string", "ref":
		if _, ok := val.(string); !ok {
			return &InvalidParameterError{
				Field:   field.Name,
				Message: fmt.Sprintf("expected string, got %T", val),
			}
		}
	case "int":
		switch val.(type) {
		case int, int64, float64:
		default:
			return &InvalidParameterError{
				Field:   field.Name,
				Message: fmt.Sprintf("expected int, got %T", val),
			}
		}
	case "bool":
		if _, ok := val.(bool); !ok {
			return &InvalidParameterError{
				Field:   field.Name,
				Message: fmt.Sprintf("expected bool, got %T", val),
			}
		}
	case "[]string", "[]ref":
		if _, ok := val.([]string); !ok {
			return &InvalidParameterError{
				Field:   field.Name,
				Message: fmt.Sprintf("expected []string, got %T", val),
			}
		}
	case "[]map":
		if _, ok := val.([]map[string]any); !ok {
			return &InvalidParameterError{
				Field:   field.Name,
				Message: fmt.Sprintf("expected []map, got %T", val),
			}
		}
	case "map":
		if _, ok := val.(map[string]any); !ok {
			return &InvalidParameterError{
				Field:   field.Name,
				Message: fmt.Sprintf("expected map, got %T", val),
			}
		}
	}
	return nil
}
