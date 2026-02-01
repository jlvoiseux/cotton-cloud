package core

func (s *Store) SetTags(urn string, tags map[string]string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byURN[urn]
	if !ok {
		return &NotFoundError{URN: urn}
	}
	for k, v := range tags {
		r.Tags[k] = v
	}
	return nil
}

func (s *Store) GetTags(urn string) (map[string]string, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	r, ok := s.byURN[urn]
	if !ok {
		return nil, &NotFoundError{URN: urn}
	}
	result := make(map[string]string, len(r.Tags))
	for k, v := range r.Tags {
		result[k] = v
	}
	return result, nil
}

func (s *Store) DeleteTags(urn string, keys []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.byURN[urn]
	if !ok {
		return &NotFoundError{URN: urn}
	}
	for _, k := range keys {
		delete(r.Tags, k)
	}
	return nil
}

func (s *Store) FilterByTag(resType, key, value string) []*Resource {
	s.mu.RLock()
	defer s.mu.RUnlock()
	var result []*Resource
	for _, r := range s.byType[resType] {
		if v, ok := r.Tags[key]; ok && v == value {
			result = append(result, r)
		}
	}
	return result
}
