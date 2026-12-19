package console

import (
	"fmt"
	"html/template"
	"sort"
	"strings"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

var funcs = template.FuncMap{
	"ago":       ago,
	"bytes":     humanBytes,
	"phase":     phaseClass,
	"tofu":      managedByTofu,
	"env":       model.Env,
	"join":      strings.Join,
	"percent":   func(f float64) string { return fmt.Sprintf("%.1f%%", f) },
	"sortedTag": sortedTags,
	"short":     shortTime,
}

func ago(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return fmt.Sprintf("%ds ago", int(d.Seconds()))
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
}

func shortTime(t time.Time) string { return t.Local().Format("15:04:05") }

// humanBytes formats the sizes templates hold, of any integer type.
func humanBytes(v any) string {
	switch x := v.(type) {
	case int:
		return model.FormatBytes(int64(x))
	case int64:
		return model.FormatBytes(x)
	case uint64:
		return model.FormatBytes(int64(x))
	}
	return fmt.Sprint(v)
}

// phaseClass is the CSS class of a phase badge.
func phaseClass(o *store.Object) string {
	if o.Deleting {
		return "deleting"
	}
	return o.Phase
}

// managedByTofu reports whether default_tags mark the resource as managed by
// OpenTofu or Terraform: a console change to it will show as drift in the
// next plan.
func managedByTofu(tags map[string]string) bool {
	for k, v := range tags {
		key := strings.NewReplacer("-", "", "_", "").Replace(strings.ToLower(k))
		val := strings.ToLower(v)
		if key == "managedby" && (strings.Contains(val, "tofu") || strings.Contains(val, "terraform")) {
			return true
		}
	}
	return false
}

type tag struct{ Key, Value string }

func sortedTags(tags map[string]string) []tag {
	out := make([]tag, 0, len(tags))
	for k, v := range tags {
		out = append(out, tag{k, v})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

// awsConfig is an SDK configuration for this instance's API: the console
// acts through the same API as Tofu.
func (c *Console) awsConfig() sdkaws.Config { return sdkclient.Config(c.Region, c.APIURL()) }
