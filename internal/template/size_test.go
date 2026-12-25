package template

import (
	"strings"
	"testing"
	"time"
)

// The parser of Kubernetes calculates each digit of a value. For a large
// exponent or a very long text, that takes seconds and much memory. Warren
// examines the length and the form first (section 6).
func TestSizeTextIsLimited(t *testing.T) {
	r := rulesOf(t, testRules)
	set := map[string]func(*Data, string){
		FieldMemoryLimit: func(d *Data, s string) { d.MemoryLimit = &s },
		FieldStorage:     func(d *Data, s string) { d.Storage = &s },
	}
	for field, put := range set {
		for name, value := range map[string]string{
			"large exponent":    "1234567890123456789e10000000",
			"long text":         "1." + strings.Repeat("0", 255*1024) + "Gi",
			"text of 65 bytes":  "1." + strings.Repeat("0", 61) + "Gi",
			"many digits":       strings.Repeat("9", 200000),
			"negative exponent": "1234567890123456789e-10000000",
		} {
			d := valid()
			put(&d, value)
			start := time.Now()
			_, v := r.Policy(testID, d)
			if v == nil || v.Text != field+": "+textNumberForm {
				t.Errorf("%s, %s: violation %+v, want the text of the form", field, name, v)
			}
			if passed := time.Since(start); passed > 500*time.Millisecond {
				t.Errorf("%s, %s: the check used %s", field, name, passed)
			}
		}
		for _, value := range []string{"1Gi", "1.5Gi", "1073741824", "1G", "1." + strings.Repeat("0", 60) + "Gi"} {
			d := valid()
			put(&d, value)
			if _, v := r.Policy(testID, d); v != nil {
				t.Errorf("%s %s: violation %+v", field, value, v)
			}
		}
	}
	// A CPU value has the same limit of the length.
	d := valid()
	d.CPULimit = text(strings.Repeat("9", 200000))
	if _, v := r.Policy(testID, d); v == nil || v.Text != FieldCPULimit+": "+textNumberForm {
		t.Errorf("cpu_limit with many digits: violation %+v, want the text of the form", v)
	}
}
