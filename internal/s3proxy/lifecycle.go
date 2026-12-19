package s3proxy

import (
	"encoding/xml"
	"fmt"
	"strings"
	"time"
)

// Lifecycle is an S3 lifecycle configuration. Expiration and the abort of
// incomplete multipart uploads are applied; transitions are accepted and
// ignored (there is one storage class), as are noncurrent-version rules
// on unversioned buckets.
type Lifecycle struct {
	XMLName xml.Name        `xml:"LifecycleConfiguration"`
	Rules   []LifecycleRule `xml:"Rule"`
}

type LifecycleRule struct {
	ID     string  `xml:"ID"`
	Status string  `xml:"Status"`
	Prefix *string `xml:"Prefix"` // the legacy spelling
	Filter *struct {
		Prefix                *string `xml:"Prefix"`
		Tag                   *Tag    `xml:"Tag"`
		ObjectSizeGreaterThan *int64  `xml:"ObjectSizeGreaterThan"`
		ObjectSizeLessThan    *int64  `xml:"ObjectSizeLessThan"`
		And                   *struct {
			Prefix                *string `xml:"Prefix"`
			Tags                  []Tag   `xml:"Tag"`
			ObjectSizeGreaterThan *int64  `xml:"ObjectSizeGreaterThan"`
			ObjectSizeLessThan    *int64  `xml:"ObjectSizeLessThan"`
		} `xml:"And"`
	} `xml:"Filter"`
	Expiration *struct {
		Days                      int    `xml:"Days"`
		Date                      string `xml:"Date"`
		ExpiredObjectDeleteMarker bool   `xml:"ExpiredObjectDeleteMarker"`
	} `xml:"Expiration"`
	AbortIncompleteMultipartUpload *struct {
		DaysAfterInitiation int `xml:"DaysAfterInitiation"`
	} `xml:"AbortIncompleteMultipartUpload"`
}

type Tag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

// Selector is what a rule's filter selects.
type Selector struct {
	Prefix    string
	Tags      []Tag
	SizeAbove int64 // 0: no bound
	SizeBelow int64 // 0: no bound
}

func (r LifecycleRule) Selector() Selector {
	var s Selector
	if r.Prefix != nil {
		s.Prefix = *r.Prefix
	}
	f := r.Filter
	if f == nil {
		return s
	}
	set := func(prefix *string, gt, lt *int64) {
		if prefix != nil {
			s.Prefix = *prefix
		}
		if gt != nil {
			s.SizeAbove = *gt
		}
		if lt != nil {
			s.SizeBelow = *lt
		}
	}
	set(f.Prefix, f.ObjectSizeGreaterThan, f.ObjectSizeLessThan)
	if f.Tag != nil {
		s.Tags = []Tag{*f.Tag}
	}
	if a := f.And; a != nil {
		set(a.Prefix, a.ObjectSizeGreaterThan, a.ObjectSizeLessThan)
		s.Tags = append(s.Tags, a.Tags...)
	}
	return s
}

// Matches reports whether an object is selected, given its tags (nil when
// not fetched: only asked for when the selector has tags).
func (s Selector) Matches(key string, size int64, tags map[string]string) bool {
	if !strings.HasPrefix(key, s.Prefix) {
		return false
	}
	if s.SizeAbove > 0 && size <= s.SizeAbove {
		return false
	}
	if s.SizeBelow > 0 && size >= s.SizeBelow {
		return false
	}
	for _, t := range s.Tags {
		if tags[t.Key] != t.Value {
			return false
		}
	}
	return true
}

// Expires reports whether an object last modified at modified is expired
// at now under the rule.
func (r LifecycleRule) Expires(modified, now time.Time) bool {
	e := r.Expiration
	if e == nil || r.Status != "Enabled" {
		return false
	}
	if e.Days > 0 {
		// S3 adds Days to the object's age and rounds up to the next
		// midnight UTC.
		due := modified.UTC().AddDate(0, 0, e.Days)
		if mid := due.Truncate(24 * time.Hour); !mid.Equal(due) {
			due = mid.Add(24 * time.Hour)
		}
		return !now.Before(due)
	}
	if e.Date != "" {
		d, err := time.Parse(time.RFC3339, e.Date)
		return err == nil && !now.Before(d)
	}
	return false
}

// ParseLifecycle reads and checks a configuration as S3 does.
func ParseLifecycle(b []byte) (Lifecycle, error) {
	var l Lifecycle
	if err := xml.Unmarshal(b, &l); err != nil {
		return l, fmt.Errorf("The XML you provided was not well-formed or did not validate against our published schema")
	}
	if len(l.Rules) == 0 || len(l.Rules) > 1000 {
		return l, fmt.Errorf("a lifecycle configuration has 1 to 1000 rules")
	}
	ids := map[string]bool{}
	for _, r := range l.Rules {
		if r.Status != "Enabled" && r.Status != "Disabled" {
			return l, fmt.Errorf("rule %q: Status must be Enabled or Disabled", r.ID)
		}
		if r.ID != "" && ids[r.ID] {
			return l, fmt.Errorf("rule ID %q is used twice", r.ID)
		}
		ids[r.ID] = true
		if e := r.Expiration; e != nil {
			n := 0
			if e.Days != 0 {
				n++
			}
			if e.Date != "" {
				n++
				if _, err := time.Parse(time.RFC3339, e.Date); err != nil {
					return l, fmt.Errorf("rule %q: Date must be an ISO 8601 midnight UTC", r.ID)
				}
			}
			if e.ExpiredObjectDeleteMarker {
				n++
			}
			if n != 1 || e.Days < 0 {
				return l, fmt.Errorf("rule %q: Expiration takes one of Days (positive), Date or ExpiredObjectDeleteMarker", r.ID)
			}
		}
		if a := r.AbortIncompleteMultipartUpload; a != nil && a.DaysAfterInitiation < 1 {
			return l, fmt.Errorf("rule %q: DaysAfterInitiation must be positive", r.ID)
		}
	}
	return l, nil
}
