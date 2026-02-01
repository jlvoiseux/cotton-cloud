package core

import (
	"sync"
	"time"
)

type Store struct {
	mu            sync.RWMutex
	byURN         map[string]*Resource
	byType        map[string][]*Resource
	byName        map[string]*Resource // key: "type:name"
	byProviderID  map[string]*Resource // key: "provider:id"
	byProviderARN map[string]*Resource // key: "provider:arn"
	schemas       *SchemaRegistry
	counters      map[string]int
	runtime       RuntimeHook
}

func NewStore(schemas *SchemaRegistry) *Store {
	return &Store{
		byURN:         make(map[string]*Resource),
		byType:        make(map[string][]*Resource),
		byName:        make(map[string]*Resource),
		byProviderID:  make(map[string]*Resource),
		byProviderARN: make(map[string]*Resource),
		schemas:       schemas,
		counters:      make(map[string]int),
	}
}

func (s *Store) SetRuntime(rt RuntimeHook) {
	s.runtime = rt
}

func (s *Store) Runtime() RuntimeHook {
	return s.runtime
}

func (s *Store) Schemas() *SchemaRegistry {
	return s.schemas
}

func (s *Store) Create(resType, name string, spec map[string]any) (*Resource, error) {
	schema := s.schemas.Get(resType)
	if schema == nil {
		return nil, &InvalidParameterError{Field: "Type", Message: "unknown resource type: " + resType}
	}

	if err := s.schemas.ValidateSpec(resType, spec); err != nil {
		return nil, err
	}

	// Apply defaults for missing optional fields
	for _, field := range schema.SpecFields {
		if _, exists := spec[field.Name]; !exists && field.Default != nil {
			spec[field.Name] = field.Default
		}
	}

	// Validate ref fields point to existing resources
	for _, field := range schema.SpecFields {
		if field.Type == "ref" {
			if val, ok := spec[field.Name]; ok {
				refURN := val.(string)
				if _, err := s.Get(refURN); err != nil {
					return nil, &RefNotFoundError{
						URN:       "",
						Field:     "Spec." + field.Name,
						TargetURN: refURN,
					}
				}
			}
		} else if field.Type == "[]ref" {
			if val, ok := spec[field.Name]; ok {
				refs := val.([]string)
				for _, refURN := range refs {
					if _, err := s.Get(refURN); err != nil {
						return nil, &RefNotFoundError{
							URN:       "",
							Field:     "Spec." + field.Name,
							TargetURN: refURN,
						}
					}
				}
			}
		}
	}

	id := GenerateID(schema.IDPrefix)
	urn := FormatURN(resType, id)

	s.mu.Lock()
	if _, exists := s.byURN[urn]; exists {
		s.mu.Unlock()
		return nil, &AlreadyExistsError{URN: urn}
	}
	s.mu.Unlock()

	now := time.Now()
	r := &Resource{
		URN:          urn,
		Type:         resType,
		ID:           id,
		Name:         name,
		Region:       "",
		Spec:         spec,
		Status:       make(map[string]any),
		Outputs:      make(map[string]any),
		Tags:         make(map[string]string),
		CreatedAt:    now,
		UpdatedAt:    now,
		ProviderID:   make(map[string]string),
		ProviderARN:  make(map[string]string),
		ProviderMeta: make(map[string]any),
	}

	// Apply status defaults
	for k, v := range schema.StatusDefaults {
		r.Status[k] = v
	}

	// Compute outputs
	if schema.ComputeOutputs != nil {
		schema.ComputeOutputs(r, s)
	}

	// Add to indexes before OnCreate so hooks can reference this resource
	s.mu.Lock()
	s.byURN[urn] = r
	s.byType[resType] = append(s.byType[resType], r)
	if name != "" {
		s.byName[resType+":"+name] = r
	}
	s.mu.Unlock()

	// Run OnCreate hook
	if schema.OnCreate != nil {
		if err := schema.OnCreate(r, s); err != nil {
			// Rollback index entries on hook failure
			s.mu.Lock()
			delete(s.byURN, urn)
			resources := s.byType[resType]
			for i, res := range resources {
				if res.URN == urn {
					s.byType[resType] = append(resources[:i], resources[i+1:]...)
					break
				}
			}
			if name != "" {
				delete(s.byName, resType+":"+name)
			}
			s.mu.Unlock()
			return nil, err
		}
	}

	return r, nil
}

func (s *Store) Get(urn string) (*Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.byURN[urn]
	if !ok {
		return nil, &NotFoundError{URN: urn}
	}
	return r, nil
}

func (s *Store) GetByProviderID(provider, id string) (*Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := provider + ":" + id
	r, ok := s.byProviderID[key]
	if !ok {
		return nil, &NotFoundError{URN: key}
	}
	return r, nil
}

func (s *Store) GetByProviderARN(provider, arn string) (*Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := provider + ":" + arn
	r, ok := s.byProviderARN[key]
	if !ok {
		return nil, &NotFoundError{URN: key}
	}
	return r, nil
}

func (s *Store) GetByName(resType, name string) (*Resource, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	key := resType + ":" + name
	r, ok := s.byName[key]
	if !ok {
		return nil, &NotFoundError{URN: key}
	}
	return r, nil
}

func (s *Store) List(resType string) []*Resource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	result := make([]*Resource, len(s.byType[resType]))
	copy(result, s.byType[resType])
	return result
}

func (s *Store) Update(urn string, spec map[string]any) (*Resource, error) {
	s.mu.Lock()
	r, ok := s.byURN[urn]
	if !ok {
		s.mu.Unlock()
		return nil, &NotFoundError{URN: urn}
	}
	s.mu.Unlock()

	// Merge spec
	for k, v := range spec {
		r.Spec[k] = v
	}
	r.UpdatedAt = time.Now()

	// Recompute outputs
	schema := s.schemas.Get(r.Type)
	if schema != nil && schema.ComputeOutputs != nil {
		schema.ComputeOutputs(r, s)
	}

	return r, nil
}

func (s *Store) Delete(urn string) error {
	s.mu.Lock()
	r, ok := s.byURN[urn]
	if !ok {
		s.mu.Unlock()
		return &NotFoundError{URN: urn}
	}
	s.mu.Unlock()

	// Run OnDelete hook first (may clean up owned sub-resources)
	schema := s.schemas.Get(r.Type)
	if schema != nil && schema.OnDelete != nil {
		if err := schema.OnDelete(r, s); err != nil {
			return err
		}
	}

	// Check if any remaining resource references this one
	s.mu.RLock()
	for _, other := range s.byURN {
		if other.URN == urn {
			continue
		}
		otherSchema := s.schemas.Get(other.Type)
		if otherSchema == nil {
			continue
		}
		for _, field := range otherSchema.SpecFields {
			if field.Type == "ref" {
				if val, ok := other.Spec[field.Name]; ok {
					if val.(string) == urn {
						s.mu.RUnlock()
						return &DependencyError{URN: urn, DependentURN: other.URN}
					}
				}
			} else if field.Type == "[]ref" {
				if val, ok := other.Spec[field.Name]; ok {
					for _, ref := range val.([]string) {
						if ref == urn {
							s.mu.RUnlock()
							return &DependencyError{URN: urn, DependentURN: other.URN}
						}
					}
				}
			}
		}
	}
	s.mu.RUnlock()

	// Remove from indexes
	s.mu.Lock()
	delete(s.byURN, urn)

	// Remove from byType
	resources := s.byType[r.Type]
	for i, res := range resources {
		if res.URN == urn {
			s.byType[r.Type] = append(resources[:i], resources[i+1:]...)
			break
		}
	}

	// Remove from byName
	if r.Name != "" {
		delete(s.byName, r.Type+":"+r.Name)
	}

	// Remove from provider indexes
	for provider, id := range r.ProviderID {
		delete(s.byProviderID, provider+":"+id)
	}
	for provider, arn := range r.ProviderARN {
		delete(s.byProviderARN, provider+":"+arn)
	}

	s.mu.Unlock()
	return nil
}

func (s *Store) SetProviderID(urn, provider, id string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byURN[urn]
	if !ok {
		return
	}
	r.ProviderID[provider] = id
	s.byProviderID[provider+":"+id] = r
}

func (s *Store) SetProviderARN(urn, provider, arn string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byURN[urn]
	if !ok {
		return
	}
	r.ProviderARN[provider] = arn
	s.byProviderARN[provider+":"+arn] = r
}

func (s *Store) IncrementCounter(key string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.counters[key]++
	return s.counters[key]
}

func (s *Store) GetCounter(key string) int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.counters[key]
}

func (s *Store) Count() int {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return len(s.byURN)
}
