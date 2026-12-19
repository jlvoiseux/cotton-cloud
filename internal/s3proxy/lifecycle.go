package s3proxy

import (
	"encoding/xml"
	"fmt"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
)

// Lifecycle is an S3 lifecycle configuration. Expiration after a number
// of days and the abort of incomplete multipart uploads are applied, to
// the objects under a prefix; transitions are accepted and ignored (there
// is one storage class), as are noncurrent-version rules on unversioned
// buckets. Other filters and expirations are not implemented.
type Lifecycle struct {
	XMLName xml.Name        `xml:"LifecycleConfiguration"`
	Rules   []LifecycleRule `xml:"Rule"`
}

type LifecycleRule struct {
	ID     string  `xml:"ID"`
	Status string  `xml:"Status"`
	Prefix *string `xml:"Prefix"` // the legacy spelling
	Filter *struct {
		Prefix *string `xml:"Prefix"`
		// Not implemented: present only to be refused.
		Tag                   *struct{} `xml:"Tag"`
		ObjectSizeGreaterThan *string   `xml:"ObjectSizeGreaterThan"`
		ObjectSizeLessThan    *string   `xml:"ObjectSizeLessThan"`
		And                   *struct{} `xml:"And"`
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

// KeyPrefix is the prefix of the keys the rule applies to.
func (r LifecycleRule) KeyPrefix() string {
	if r.Filter != nil && r.Filter.Prefix != nil {
		return *r.Filter.Prefix
	}
	if r.Prefix != nil {
		return *r.Prefix
	}
	return ""
}

// Expires reports whether an object last modified at modified is expired
// at now under the rule.
func (r LifecycleRule) Expires(modified, now time.Time) bool {
	e := r.Expiration
	if e == nil || r.Status != "Enabled" || e.Days <= 0 {
		return false
	}
	// S3 adds Days to the object's age and rounds up to the next midnight
	// UTC.
	due := modified.UTC().AddDate(0, 0, e.Days)
	if mid := due.Truncate(24 * time.Hour); !mid.Equal(due) {
		due = mid.Add(24 * time.Hour)
	}
	return !now.Before(due)
}

func notImplemented(what string) error {
	return &apierr.NotImplementedError{Service: "s3", Operation: "PutBucketLifecycleConfiguration with " + what}
}

// ParseLifecycle reads and checks a configuration as S3 does. Features
// Cotton Cloud does not apply are refused with an apierr.NotImplementedError.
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
		if f := r.Filter; f != nil {
			switch {
			case f.Tag != nil, f.And != nil:
				return l, notImplemented("a tag or And filter")
			case f.ObjectSizeGreaterThan != nil, f.ObjectSizeLessThan != nil:
				return l, notImplemented("an object size filter")
			}
		}
		if e := r.Expiration; e != nil {
			switch {
			case strings.TrimSpace(e.Date) != "":
				return l, notImplemented("an expiration Date")
			case e.ExpiredObjectDeleteMarker:
				return l, notImplemented("ExpiredObjectDeleteMarker")
			case e.Days < 1:
				return l, fmt.Errorf("rule %q: Expiration Days must be positive", r.ID)
			}
		}
		if a := r.AbortIncompleteMultipartUpload; a != nil && a.DaysAfterInitiation < 1 {
			return l, fmt.Errorf("rule %q: DaysAfterInitiation must be positive", r.ID)
		}
	}
	return l, nil
}
