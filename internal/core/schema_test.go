package core

import (
	"errors"
	"testing"
)

func testSchema() *ResourceSchema {
	return &ResourceSchema{
		Type:     "test-resource",
		IDPrefix: "test",
		SpecFields: []FieldDef{
			{Name: "Name", Type: "string", Required: true},
			{Name: "Count", Type: "int", Required: false, Default: 1},
			{Name: "Enabled", Type: "bool", Required: false},
			{Name: "Tags", Type: "[]string", Required: false},
			{Name: "Config", Type: "map", Required: false},
			{Name: "Items", Type: "[]map", Required: false},
			{Name: "ParentRef", Type: "ref", Required: false, RefType: "parent-resource"},
		},
		StatusDefaults: map[string]any{
			"State": "active",
		},
	}
}

func TestSchemaRegistryRegisterAndGet(t *testing.T) {
	reg := NewSchemaRegistry()
	schema := testSchema()
	reg.Register(schema)

	got := reg.Get("test-resource")
	if got == nil {
		t.Fatal("Get() returned nil for registered schema")
	}
	if got.Type != "test-resource" {
		t.Errorf("Type = %q, want %q", got.Type, "test-resource")
	}

	if reg.Get("nonexistent") != nil {
		t.Error("Get() should return nil for unregistered type")
	}
}

func TestValidateSpecValid(t *testing.T) {
	reg := NewSchemaRegistry()
	reg.Register(testSchema())

	err := reg.ValidateSpec("test-resource", map[string]any{
		"Name":    "hello",
		"Count":   42,
		"Enabled": true,
		"Tags":    []string{"a", "b"},
		"Config":  map[string]any{"key": "val"},
		"Items":   []map[string]any{{"x": 1}},
	})
	if err != nil {
		t.Fatalf("ValidateSpec() error: %v", err)
	}
}

func TestValidateSpecMissingRequired(t *testing.T) {
	reg := NewSchemaRegistry()
	reg.Register(testSchema())

	err := reg.ValidateSpec("test-resource", map[string]any{
		"Count": 1,
	})
	if err == nil {
		t.Fatal("ValidateSpec() should fail for missing required field")
	}
	var ipe *InvalidParameterError
	if !errors.As(err, &ipe) {
		t.Fatalf("expected InvalidParameterError, got %T", err)
	}
	if ipe.Field != "Name" {
		t.Errorf("Field = %q, want %q", ipe.Field, "Name")
	}
}

func TestValidateSpecWrongType(t *testing.T) {
	reg := NewSchemaRegistry()
	reg.Register(testSchema())

	err := reg.ValidateSpec("test-resource", map[string]any{
		"Name": 123, // should be string
	})
	if err == nil {
		t.Fatal("ValidateSpec() should fail for wrong type")
	}
	var ipe *InvalidParameterError
	if !errors.As(err, &ipe) {
		t.Fatalf("expected InvalidParameterError, got %T", err)
	}
}

func TestValidateSpecUnknownFieldIgnored(t *testing.T) {
	reg := NewSchemaRegistry()
	reg.Register(testSchema())

	err := reg.ValidateSpec("test-resource", map[string]any{
		"Name":         "hello",
		"UnknownField": "ignored",
	})
	if err != nil {
		t.Fatalf("ValidateSpec() should ignore unknown fields, got: %v", err)
	}
}

func TestValidateSpecUnknownType(t *testing.T) {
	reg := NewSchemaRegistry()
	err := reg.ValidateSpec("nonexistent", map[string]any{})
	if err == nil {
		t.Fatal("ValidateSpec() should fail for unknown resource type")
	}
}

func TestValidateSpecRefField(t *testing.T) {
	reg := NewSchemaRegistry()
	schema := testSchema()
	reg.Register(schema)

	// ref field should accept string
	err := reg.ValidateSpec("test-resource", map[string]any{
		"Name":      "hello",
		"ParentRef": "urn:cotton:parent-resource/par-abc",
	})
	if err != nil {
		t.Fatalf("ValidateSpec() error: %v", err)
	}

	// Verify ref type is recorded in schema
	for _, f := range schema.SpecFields {
		if f.Name == "ParentRef" {
			if f.RefType != "parent-resource" {
				t.Errorf("RefType = %q, want %q", f.RefType, "parent-resource")
			}
			return
		}
	}
	t.Fatal("ParentRef field not found in schema")
}

func TestValidateSpecWithValidator(t *testing.T) {
	reg := NewSchemaRegistry()
	schema := &ResourceSchema{
		Type:     "validated",
		IDPrefix: "val",
		SpecFields: []FieldDef{
			{
				Name:     "Port",
				Type:     "int",
				Required: true,
				Validators: []func(any) error{
					func(v any) error {
						var n int
						switch val := v.(type) {
						case int:
							n = val
						case float64:
							n = int(val)
						}
						if n < 1 || n > 65535 {
							return errors.New("port must be between 1 and 65535")
						}
						return nil
					},
				},
			},
		},
	}
	reg.Register(schema)

	err := reg.ValidateSpec("validated", map[string]any{"Port": 8080})
	if err != nil {
		t.Fatalf("valid port should pass: %v", err)
	}

	err = reg.ValidateSpec("validated", map[string]any{"Port": 0})
	if err == nil {
		t.Fatal("invalid port should fail")
	}
}
