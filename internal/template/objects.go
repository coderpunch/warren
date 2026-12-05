package template

import (
	"encoding/json"
	"regexp"
	"strings"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// The ConfigMap of a user template (docs/specs/06-writable-templates.md,
// section 7.1). It does not have the labels template, scope, and owner of a
// sandbox object.
const (
	// NamePrefix is the start of the name of each ConfigMap. The rest of
	// the name is the template ID.
	NamePrefix = "warren-template-"
	// LabelManagedBy and ManagedByValue are the label of each object that
	// warren made.
	LabelManagedBy = "app.kubernetes.io/managed-by"
	ManagedByValue = "warren"
	// LabelKind and KindValue select the ConfigMaps of the user templates.
	LabelKind = "warren.coderpunch.io/kind"
	KindValue = "template"
	// Selector is the label selector of the ConfigMaps.
	Selector = LabelKind + "=" + KindValue
	// AnnotationDeleting marks a template in deletion. The value is the
	// time of the delete call, in the form of RFC 3339.
	AnnotationDeleting = "warren.coderpunch.io/deleting"
	// DataKey is the key of the ConfigMap with the stored data.
	DataKey = "template.json"
	// storedVersion is the version of the stored data. A different
	// version can come from a different version of warren.
	storedVersion = 1
)

// idForm is the form of a template ID: a UUID in lower-case letters. Open
// WebUI 0.13.4 always sends this form (docs/protocol.md, section 4.6.1).
var idForm = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// ValidID reports whether a text is a template ID: 36 characters, with
// lower-case hexadecimal digits and hyphens in groups of 8, 4, 4, 4, and
// 12. Such an ID is a correct part of an object name and a correct label
// value.
func ValidID(id string) bool { return idForm.MatchString(id) }

// ObjectName returns the name of the ConfigMap of a template ID. The caller
// examines the ID with ValidID first.
func ObjectName(id string) string { return NamePrefix + id }

// idOf returns the template ID of a ConfigMap name.
func idOf(name string) (string, bool) {
	id, ok := strings.CutPrefix(name, NamePrefix)
	return id, ok && ValidID(id)
}

// stored is the content of the key DataKey.
type stored struct {
	Version int             `json:"version"`
	Data    json.RawMessage `json:"data"`
}

// encode makes the content of the key DataKey. The data has each of the
// eight fields, also a field that is null.
func encode(d Data) (string, error) {
	data, err := json.Marshal(d)
	if err != nil {
		return "", err
	}
	raw, err := json.Marshal(stored{Version: storedVersion, Data: data})
	return string(raw), err
}

// The causes of a held template in the log. Each cause is a constant, or a
// constant with a field name of this package: a ConfigMap can have text of
// a user, and that text never goes into a log record.
const (
	causeNoKey     = "the ConfigMap has no key " + DataKey
	causeJSON      = "the key " + DataKey + " is not a JSON object with the keys version and data"
	causeVersion   = "the data has a version that is not 1"
	causeNotObject = "the data is not a JSON object"
)

// decode reads the stored data of a ConfigMap. For data that warren cannot
// read, it returns the cause.
func decode(cm *corev1.ConfigMap) (Data, string) {
	raw, ok := cm.Data[DataKey]
	if !ok {
		return Data{}, causeNoKey
	}
	var s stored
	if json.Unmarshal([]byte(raw), &s) != nil || kind([]byte(raw)) != '{' {
		return Data{}, causeJSON
	}
	if s.Version != storedVersion {
		return Data{}, causeVersion
	}
	d, v := ParseData(s.Data)
	if v != nil {
		if v.Field == "" {
			return Data{}, causeNotObject
		}
		return Data{}, "the field " + v.Field + " has the wrong type"
	}
	return d, ""
}

// newObject makes the ConfigMap of a new template.
func newObject(namespace, id, content string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      ObjectName(id),
			Namespace: namespace,
			Labels:    map[string]string{LabelManagedBy: ManagedByValue, LabelKind: KindValue},
		},
		Data: map[string]string{DataKey: content},
	}
}
