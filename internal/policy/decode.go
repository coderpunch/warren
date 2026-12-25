package policy

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	yaml "go.yaml.in/yaml/v3"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/coderpunch/warren/internal/schedule"
	"github.com/coderpunch/warren/internal/scope"
)

// The decoder reads the YAML nodes directly. A conversion to Go values with
// the YAML library is not strict: it ignores a second document, it accepts a
// key in a different letter case, it lets the last of two equal keys win,
// and it can change a value that is not a string, for example the number 007.

// lineError is an error with the line of the YAML node.
func lineError(n *yaml.Node, format string, args ...any) error {
	return fmt.Errorf("line %d: %s", n.Line, fmt.Sprintf(format, args...))
}

// plain refuses the YAML functions that make a file hard to examine.
func plain(n *yaml.Node) error {
	if n.Kind == yaml.AliasNode || n.Anchor != "" {
		return lineError(n, "anchors and aliases are not permitted")
	}
	return nil
}

// field reads the value of one key.
type field func(v *yaml.Node) error

// mapping reads a mapping with a fixed set of keys.
func mapping(n *yaml.Node, what string, fields map[string]field) error {
	if err := plain(n); err != nil {
		return err
	}
	if n.Kind != yaml.MappingNode {
		return lineError(n, "%s must be a mapping", what)
	}
	seen := map[string]bool{}
	for i := 0; i+1 < len(n.Content); i += 2 {
		k, v := n.Content[i], n.Content[i+1]
		if err := plain(k); err != nil {
			return err
		}
		if k.Kind != yaml.ScalarNode || k.Tag != "!!str" {
			return lineError(k, "a key of %s must be a string", what)
		}
		read, known := fields[k.Value]
		if !known {
			return lineError(k, "unknown key %q in %s", k.Value, what)
		}
		if seen[k.Value] {
			return lineError(k, "the key %q occurs two times", k.Value)
		}
		seen[k.Value] = true
		if err := plain(v); err != nil {
			return err
		}
		if err := read(v); err != nil {
			return err
		}
	}
	return nil
}

// text reads a string. A value that YAML reads as a number, a boolean, or
// null is an error, because its text form is not certain.
func text(v *yaml.Node, key string) (string, error) {
	if v.Kind != yaml.ScalarNode || v.Tag != "!!str" {
		return "", lineError(v, "%q must be a string (put the value in quotation marks)", key)
	}
	return v.Value, nil
}

func textInto(dst *string, key string) field {
	return func(v *yaml.Node) error {
		s, err := text(v, key)
		if err != nil {
			return err
		}
		if s == "" {
			return lineError(v, "%q is empty (remove the key to use the default)", key)
		}
		*dst = s
		return nil
	}
}

// plainNumber is a decimal number with no sign, no exponent, and no
// leading zero. YAML and Kubernetes read such a number the same.
var plainNumber = regexp.MustCompile(`^(0|[1-9][0-9]*)(\.[0-9]+)?$`)

// maxQuantityText is the maximum number of bytes of a quantity.
const maxQuantityText = 64

// largeExponent is an exponent of 100 or more, or of -100 or less. In a
// text of maxQuantityText bytes, no value with such an exponent is in the
// limits of warren.
var largeExponent = regexp.MustCompile(`[eE][+-]?0*[1-9][0-9]{2,}$`)

// ParseQuantity reads a quantity from a text of a user or of the policy
// file. The parser of Kubernetes calculates each digit of a value. For a
// very long text or a large exponent, that takes seconds and much memory.
// Thus ParseQuantity refuses such a text first.
func ParseQuantity(text string) (resource.Quantity, error) {
	if len(text) > maxQuantityText || largeExponent.MatchString(text) {
		return resource.Quantity{}, errors.New("the quantity is too long, or its exponent is too large")
	}
	return resource.ParseQuantity(text)
}

// quantity reads a Kubernetes quantity. A CPU quantity is, for example,
// 500m, 0.5, or 2. A size is, for example, 512Mi or 2Gi.
func quantity(v *yaml.Node, key string, size bool) (resource.Quantity, error) {
	var zero resource.Quantity
	example := "for example 500m or 2"
	if size {
		example = "for example 512Mi or 2Gi"
	}
	if v.Kind != yaml.ScalarNode {
		return zero, lineError(v, "%q must be a quantity, %s", key, example)
	}
	switch v.Tag {
	case "!!str":
	case "!!int", "!!float":
		// Use the text of the file. YAML reads 010 and 0x10 as different
		// numbers than Kubernetes does.
		if !plainNumber.MatchString(v.Value) {
			return zero, lineError(v, "%q: put the value %s in quotation marks", key, v.Value)
		}
	default:
		return zero, lineError(v, "%q must be a quantity, %s", key, example)
	}
	q, err := ParseQuantity(v.Value)
	if err != nil {
		return zero, lineError(v, "%q: %q is not a quantity, %s", key, v.Value, example)
	}
	// Open WebUI shows the sizes of a template, and it cannot read the
	// exponent form (docs/protocol.md, section 4.6).
	if size && q.Format == resource.DecimalExponent {
		return zero, lineError(v, "%q: write %q with a unit, %s", key, v.Value, example)
	}
	return q, nil
}

// days is a whole number of days, for example 30d.
var days = regexp.MustCompile(`^([1-9][0-9]{0,4})d$`)

// duration reads a time such as 30m, 12h, 30d, or 0. The unit "d" is one
// day of 24 hours. The time format of Go has no unit for days, and a value
// such as 720h is not easy to read.
func duration(v *yaml.Node, key string) (time.Duration, error) {
	if v.Kind == yaml.ScalarNode && v.Tag == "!!int" && v.Value == "0" {
		return 0, nil
	}
	s, err := text(v, key)
	if err != nil {
		return 0, lineError(v, "%q must be a time, for example 30m, 12h, or 30d", key)
	}
	if m := days.FindStringSubmatch(s); m != nil {
		n, _ := strconv.Atoi(m[1])
		return time.Duration(n) * 24 * time.Hour, nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, lineError(v, "%q: %q is not a time, for example 30m, 12h, or 30d", key, s)
	}
	return d, nil
}

// boolean reads true or false.
func boolean(v *yaml.Node, key string) (bool, error) {
	if v.Kind != yaml.ScalarNode || v.Tag != "!!bool" || (v.Value != "true" && v.Value != "false") {
		return false, lineError(v, "%q must be true or false", key)
	}
	return v.Value == "true", nil
}

// integer reads a whole number with no sign.
func integer(v *yaml.Node, key string) (int64, error) {
	if v.Kind != yaml.ScalarNode || v.Tag != "!!int" || !plainNumber.MatchString(v.Value) {
		return 0, lineError(v, "%q must be a whole number", key)
	}
	n, err := strconv.ParseInt(v.Value, 10, 64)
	if err != nil {
		return 0, lineError(v, "%q must be a whole number", key)
	}
	return n, nil
}

// textList reads a list of strings.
func textList(v *yaml.Node, key string) ([]string, error) {
	if v.Kind != yaml.SequenceNode {
		return nil, lineError(v, "%q must be a list", key)
	}
	if len(v.Content) == 0 {
		return nil, lineError(v, "%q is an empty list (remove the key to use the default)", key)
	}
	out := make([]string, 0, len(v.Content))
	for _, item := range v.Content {
		if err := plain(item); err != nil {
			return nil, err
		}
		s, err := text(item, "an item of "+key)
		if err != nil {
			return nil, err
		}
		out = append(out, s)
	}
	return out, nil
}

// textMap reads a mapping from strings to strings.
func textMap(v *yaml.Node, key string) (map[string]string, error) {
	if v.Kind != yaml.MappingNode {
		return nil, lineError(v, "%q must be a mapping", key)
	}
	out := map[string]string{}
	for i := 0; i+1 < len(v.Content); i += 2 {
		k, val := v.Content[i], v.Content[i+1]
		if err := plain(k); err != nil {
			return nil, err
		}
		if err := plain(val); err != nil {
			return nil, err
		}
		name, err := text(k, "a key of "+key)
		if err != nil {
			return nil, err
		}
		if _, dup := out[name]; dup {
			return nil, lineError(k, "the key %q occurs two times", name)
		}
		value, err := text(val, key+"."+name)
		if err != nil {
			return nil, err
		}
		out[name] = value
	}
	return out, nil
}

// decodeFile reads the file into the defaults, the policies, and the
// template rules. It does not merge the defaults and the policies. It also
// returns the line of each policy.
func decodeFile(data []byte) (Spec, []Policy, []int, TemplateRules, error) {
	var defaults Spec
	var none TemplateRules
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var doc yaml.Node
	if err := dec.Decode(&doc); err != nil {
		if errors.Is(err, io.EOF) {
			return defaults, nil, nil, none, errors.New("the file is empty")
		}
		return defaults, nil, nil, none, err
	}
	var second yaml.Node
	if err := dec.Decode(&second); !errors.Is(err, io.EOF) {
		return defaults, nil, nil, none, errors.New("the file has more than one YAML document")
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) != 1 || doc.Content[0].Kind != yaml.MappingNode {
		return defaults, nil, nil, none, errors.New("the file must be a mapping with the key \"policies\"")
	}
	var policies []Policy
	var lines []int
	var templates *templateKey
	err := mapping(doc.Content[0], "the file", map[string]field{
		"templates": func(v *yaml.Node) error {
			var err error
			templates, err = decodeTemplates(v, keyNode(doc.Content[0], "templates"))
			return err
		},
		"defaults": func(v *yaml.Node) error {
			if err := mapping(v, "\"defaults\"", specFields(&defaults)); err != nil {
				return err
			}
			// The storage type has a different default for each scope. A
			// type in the defaults would change all scopes with no message.
			if defaults.Storage.Type != "" {
				return lineError(v, "\"storage.type\" is not permitted in the defaults. Set it in each policy.")
			}
			if err := defaults.validate(maxEnvVariables); err != nil {
				return lineError(v, "defaults: %v", err)
			}
			return nil
		},
		"policies": func(v *yaml.Node) error {
			if v.Kind != yaml.SequenceNode {
				return lineError(v, "\"policies\" must be a list")
			}
			for _, item := range v.Content {
				var p Policy
				fields := specFields(&p.Spec)
				fields["id"] = textInto(&p.ID, "id")
				fields["name"] = textInto(&p.Name, "name")
				fields["scope"] = func(v *yaml.Node) error {
					s, err := text(v, "scope")
					p.Scope = scope.Kind(s)
					return err
				}
				fields["users"] = func(v *yaml.Node) error {
					list, err := textList(v, "users")
					p.Users = list
					return err
				}
				if err := mapping(item, "a policy", fields); err != nil {
					return err
				}
				// Find errors of one policy here, where the line is known.
				if err := p.Spec.validate(maxEnvVariables); err != nil {
					return lineError(item, "policy %q: %v", p.ID, err)
				}
				policies = append(policies, p)
				lines = append(lines, item.Line)
			}
			return nil
		},
	})
	if err != nil {
		return defaults, nil, nil, none, err
	}
	rules := DefaultTemplateRules(defaults)
	if templates != nil {
		// The key "templates" can come before the key "defaults" in the
		// file. Thus the checks that need the defaults come here.
		if rules, err = templates.finish(defaults); err != nil {
			return defaults, nil, nil, none, err
		}
	}
	return defaults, policies, lines, rules, nil
}

// specFields returns the readers for the keys that a policy and the
// defaults share.
func specFields(s *Spec) map[string]field {
	return map[string]field{
		"image": textInto(&s.Image, "image"),
		"imagePullPolicy": func(v *yaml.Node) error {
			p, err := text(v, "imagePullPolicy")
			s.ImagePullPolicy = corev1.PullPolicy(p)
			return err
		},
		"imagePullSecrets": func(v *yaml.Node) error {
			list, err := textList(v, "imagePullSecrets")
			s.ImagePullSecrets = list
			return err
		},
		"runtimeClassName": textInto(&s.RuntimeClassName, "runtimeClassName"),
		"resources": func(v *yaml.Node) error {
			return mapping(v, "\"resources\"", map[string]field{
				"requests": resourceList(&s.Resources.Requests, "resources.requests"),
				"limits":   resourceList(&s.Resources.Limits, "resources.limits"),
			})
		},
		"storage": func(v *yaml.Node) error {
			return mapping(v, "\"storage\"", map[string]field{
				"type": func(v *yaml.Node) error {
					t, err := text(v, "storage.type")
					s.Storage.Type = StorageType(t)
					return err
				},
				"size": func(v *yaml.Node) error {
					q, err := quantity(v, "storage.size", true)
					s.Storage.Size = &q
					return err
				},
				"storageClassName": textInto(&s.Storage.StorageClassName, "storage.storageClassName"),
				"retention": func(v *yaml.Node) error {
					d, err := duration(v, "storage.retention")
					s.Storage.Retention = &d
					return err
				},
			})
		},
		"env": func(v *yaml.Node) error {
			m, err := textMap(v, "env")
			s.Env = m
			return err
		},
		"idleTimeout": func(v *yaml.Node) error {
			d, err := duration(v, "idleTimeout")
			s.IdleTimeout = &d
			return err
		},
		"maxLifetime": func(v *yaml.Node) error {
			d, err := duration(v, "maxLifetime")
			s.MaxLifetime = &d
			return err
		},
		"nodeSelector": func(v *yaml.Node) error {
			m, err := textMap(v, "nodeSelector")
			s.NodeSelector = m
			return err
		},
		"command": func(v *yaml.Node) error {
			list, err := textList(v, "command")
			s.Command = list
			return err
		},
		"runAsUser": func(v *yaml.Node) error {
			n, err := integer(v, "runAsUser")
			s.RunAsUser = &n
			return err
		},
		"userNamespace": func(v *yaml.Node) error {
			b, err := boolean(v, "userNamespace")
			s.UserNamespace = &b
			return err
		},
		"network": func(v *yaml.Node) error {
			if v.Kind == yaml.MappingNode && len(v.Content) == 0 {
				return lineError(v, "\"network\" is empty (remove the key to use the default)")
			}
			return mapping(v, "\"network\"", map[string]field{
				"egress": func(v *yaml.Node) error {
					// An empty mode is not "none". It would give the
					// default, which is "internet".
					var mode string
					err := textInto(&mode, "network.egress")(v)
					s.Network.Egress = EgressMode(mode)
					return err
				},
				"dns": func(v *yaml.Node) error {
					b, err := boolean(v, "network.dns")
					s.Network.DNS = &b
					return err
				},
				"allow": func(v *yaml.Node) error {
					if v.Kind != yaml.SequenceNode {
						return lineError(v, "\"network.allow\" must be a list")
					}
					s.Network.Allow = []Destination{}
					for _, item := range v.Content {
						var d Destination
						err := mapping(item, "an item of \"network.allow\"", map[string]field{
							"cidr":      textInto(&d.CIDR, "cidr"),
							"namespace": textInto(&d.Namespace, "namespace"),
							"podLabels": func(v *yaml.Node) error {
								m, err := textMap(v, "podLabels")
								d.PodLabels = m
								return err
							},
							"ports": func(v *yaml.Node) error {
								if v.Kind != yaml.SequenceNode || len(v.Content) == 0 {
									return lineError(v, "\"ports\" must be a list of port numbers (remove the key to permit all ports)")
								}
								for _, p := range v.Content {
									if err := plain(p); err != nil {
										return err
									}
									n, err := integer(p, "an item of ports")
									if err != nil {
										return err
									}
									if n > 65535 {
										return lineError(p, "%d is not a port number", n)
									}
									d.Ports = append(d.Ports, int32(n))
								}
								return nil
							},
						})
						if err != nil {
							return err
						}
						if d.CIDR == "" && d.Namespace == "" {
							return lineError(item, "an item of \"network.allow\" must have the key \"cidr\", or the keys \"namespace\" and \"podLabels\"")
						}
						s.Network.Allow = append(s.Network.Allow, d)
					}
					return nil
				},
			})
		},
		"reset": func(v *yaml.Node) error {
			var value, zone string
			var hasSchedule, hasZone bool
			err := mapping(v, "\"reset\"", map[string]field{
				"schedule": func(v *yaml.Node) error {
					var err error
					value, err = text(v, "reset.schedule")
					hasSchedule = true
					return err
				},
				"timeZone": func(v *yaml.Node) error {
					var err error
					zone, err = text(v, "reset.timeZone")
					hasZone = true
					return err
				},
			})
			if err != nil {
				return err
			}
			if !hasSchedule {
				return lineError(v, "\"reset\" must have the key \"schedule\"")
			}
			if !hasZone {
				zone = "UTC"
			}
			r, err := schedule.Parse(value, zone)
			if err != nil {
				return lineError(v, "reset: %v", err)
			}
			s.Reset = r
			return nil
		},
		"tolerations": func(v *yaml.Node) error {
			if v.Kind != yaml.SequenceNode {
				return lineError(v, "\"tolerations\" must be a list")
			}
			s.Tolerations = []corev1.Toleration{}
			for _, item := range v.Content {
				var t corev1.Toleration
				var key, operator, value, effect string
				err := mapping(item, "a toleration", map[string]field{
					"key":      textInto(&key, "key"),
					"operator": textInto(&operator, "operator"),
					"value":    textInto(&value, "value"),
					"effect":   textInto(&effect, "effect"),
					"tolerationSeconds": func(v *yaml.Node) error {
						if v.Kind != yaml.ScalarNode || (v.Tag != "!!int" && v.Tag != "!!str") || !plainNumber.MatchString(v.Value) {
							return lineError(v, "\"tolerationSeconds\" must be a number of seconds")
						}
						n, err := strconv.ParseInt(v.Value, 10, 64)
						if err != nil {
							return lineError(v, "\"tolerationSeconds\" must be a number of seconds")
						}
						t.TolerationSeconds = &n
						return nil
					},
				})
				if err != nil {
					return err
				}
				t.Key, t.Operator, t.Value, t.Effect = key, corev1.TolerationOperator(operator), value, corev1.TaintEffect(effect)
				s.Tolerations = append(s.Tolerations, t)
			}
			return nil
		},
	}
}

// resourceList reads the mapping of one resource list.
func resourceList(dst *corev1.ResourceList, key string) field {
	return func(v *yaml.Node) error {
		list := corev1.ResourceList{}
		read := func(name corev1.ResourceName) field {
			return func(v *yaml.Node) error {
				q, err := quantity(v, key+"."+string(name), name != corev1.ResourceCPU)
				list[name] = q
				return err
			}
		}
		fields := map[string]field{}
		for _, name := range resourceNames {
			fields[string(name)] = read(name)
		}
		if err := mapping(v, "\""+key+"\"", fields); err != nil {
			return err
		}
		*dst = list
		return nil
	}
}

// keyNode returns the key node of a mapping for a key, or nil.
func keyNode(n *yaml.Node, key string) *yaml.Node {
	if n.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(n.Content); i += 2 {
		if n.Content[i].Value == key {
			return n.Content[i]
		}
	}
	return nil
}

// templateKey has the values of the key "templates" as decodeTemplates
// read them, and the nodes for the error messages of finish.
type templateKey struct {
	rules TemplateRules
	// key is the key node of "templates". base is the key node of
	// "templates.base", or nil.
	key, base *yaml.Node
	// defaultProfile is the value node of
	// "templates.defaultNetworkProfile", or nil.
	defaultProfile *yaml.Node
}

// profileName is the form of a name of templates.networkProfiles.
var profileName = regexp.MustCompile(`^[a-z0-9-]{1,63}$`)

// allowedImage is the form of a pattern of templates.allowedImages: the
// characters of an image reference, and "*". validImagePattern refuses a
// "*" before the first "/", and a first part that is not a registry host.
var allowedImage = regexp.MustCompile(`^[a-zA-Z0-9*][a-zA-Z0-9._/:@*-]*$`)

// decodeTemplates reads the key "templates"
// (docs/specs/06-writable-templates.md, section 4). key is the key node of
// "templates". The checks that need the defaults of the file are in finish.
func decodeTemplates(templates, key *yaml.Node) (*templateKey, error) {
	t := &templateKey{rules: DefaultTemplateRules(Spec{}), key: key}
	r := &t.rules
	err := mapping(templates, "\"templates\"", map[string]field{
		"enabled": func(v *yaml.Node) error {
			b, err := boolean(v, "templates.enabled")
			r.Enabled = b
			return err
		},
		"maxTemplates": func(v *yaml.Node) error {
			n, err := integer(v, "templates.maxTemplates")
			if err != nil {
				return err
			}
			if n < 1 || n > math.MaxInt32 {
				return lineError(v, "\"templates.maxTemplates\" must be a number from 1 to %d", math.MaxInt32)
			}
			r.MaxTemplates = int(n)
			return nil
		},
		"scopes": func(v *yaml.Node) error {
			list, err := textList(v, "templates.scopes")
			if err != nil {
				return err
			}
			r.Scopes = nil
			for i, s := range list {
				k := scope.Kind(s)
				if !scope.ValidKind(k) {
					return lineError(v.Content[i], "an item of \"templates.scopes\" must be user, chat, model, or shared, not %q", s)
				}
				if slices.Contains(r.Scopes, k) {
					return lineError(v.Content[i], "the scope %q occurs two times in \"templates.scopes\"", s)
				}
				r.Scopes = append(r.Scopes, k)
			}
			return nil
		},
		"limits": func(v *yaml.Node) error {
			read := func(dst *resource.Quantity, name string, size bool) field {
				return func(v *yaml.Node) error {
					q, err := quantity(v, "templates.limits."+name, size)
					*dst = q
					return err
				}
			}
			err := mapping(v, "\"templates.limits\"", map[string]field{
				"cpu":     read(&r.Limits.CPU, "cpu", false),
				"memory":  read(&r.Limits.Memory, "memory", true),
				"storage": read(&r.Limits.Storage, "storage", true),
			})
			if err != nil {
				return err
			}
			// The limits of a policy have the same minimums and maximums.
			// A smaller maximum gives no valid template.
			limits := corev1.ResourceRequirements{Limits: corev1.ResourceList{
				corev1.ResourceCPU:    r.Limits.CPU,
				corev1.ResourceMemory: r.Limits.Memory,
			}}
			if err := validateResources(limits); err != nil {
				return lineError(v, "templates.limits: %v", err)
			}
			size := r.Limits.Storage
			if err := (Storage{Size: &size}).validate(); err != nil {
				return lineError(v, "templates.limits: %v", err)
			}
			return nil
		},
		"allowedImages": func(v *yaml.Node) error {
			list, err := textList(v, "templates.allowedImages")
			if err != nil {
				return err
			}
			for i, p := range list {
				if err := validImagePattern(p); err != nil {
					return lineError(v.Content[i], "templates.allowedImages: %v", err)
				}
			}
			r.AllowedImages = list
			return nil
		},
		"networkProfiles": func(v *yaml.Node) error {
			profiles, err := networkProfiles(v)
			r.NetworkProfiles = profiles
			return err
		},
		"defaultNetworkProfile": func(v *yaml.Node) error {
			t.defaultProfile = v
			return textInto(&r.DefaultNetworkProfile, "templates.defaultNetworkProfile")(v)
		},
		"base": func(v *yaml.Node) error {
			t.base = keyNode(templates, "base")
			return t.decodeBase(v)
		},
	})
	if err != nil {
		return nil, err
	}
	return t, nil
}

// validImagePattern examines a pattern of templates.allowedImages. The
// registry host of a pattern must be exact: a "*" before the first "/"
// could permit the images of a different registry
// (docs/specs/06-writable-templates.md, open item O22). The first part
// must also be a registry host: a name with a "." or a ":", or the name
// "localhost". The container runtime reads a different first part as a
// namespace on Docker Hub, and the owner of that namespace can publish
// images there (open item O26). Warren adds no default registry, thus a
// Docker Hub image needs the form docker.io/<namespace>/<name>.
func validImagePattern(p string) error {
	if len(p) > maxImage || !allowedImage.MatchString(p) {
		return fmt.Errorf("%q is not an image reference with \"*\"", p)
	}
	host, _, found := strings.Cut(p, "/")
	if !found {
		return fmt.Errorf("%q has no \"/\". Write the image with its registry, for example registry.example/terminals/*", p)
	}
	if strings.Contains(host, "*") {
		return fmt.Errorf("%q has a \"*\" before the first \"/\". The registry must be exact", p)
	}
	if !strings.ContainsAny(host, ".:") && host != "localhost" {
		return fmt.Errorf("%q does not start with a registry host: the part before the first \"/\" must have a \".\" or a \":\", "+
			"or be \"localhost\". The container runtime can read %q as a namespace on Docker Hub. "+
			"For an image of Docker Hub, write the form docker.io/<namespace>/<name>", p, host)
	}
	return nil
}

// networkProfiles reads templates.networkProfiles. A profile has the keys
// of "network". It is the complete network setting of a user template.
func networkProfiles(v *yaml.Node) (map[string]Network, error) {
	if v.Kind != yaml.MappingNode {
		return nil, lineError(v, "\"templates.networkProfiles\" must be a mapping")
	}
	if len(v.Content) == 0 {
		return nil, lineError(v, "\"templates.networkProfiles\" is empty (remove the key to use the default)")
	}
	if len(v.Content)/2 > maxNetworkProfiles {
		return nil, lineError(v, "\"templates.networkProfiles\" has more than %d names", maxNetworkProfiles)
	}
	out := map[string]Network{}
	for i := 0; i+1 < len(v.Content); i += 2 {
		k, val := v.Content[i], v.Content[i+1]
		if err := plain(k); err != nil {
			return nil, err
		}
		if err := plain(val); err != nil {
			return nil, err
		}
		name, err := text(k, "a name of templates.networkProfiles")
		if err != nil {
			return nil, err
		}
		if !profileName.MatchString(name) {
			return nil, lineError(k, "the profile name %q must have 1 to 63 characters: lower-case letters, digits, and '-'", name)
		}
		// A file policy with destinations shows the word "custom"
		// (Network.Profile).
		if name == "custom" {
			return nil, lineError(k, "the profile name \"custom\" is not permitted. A file policy with destinations shows this word.")
		}
		if _, dup := out[name]; dup {
			return nil, lineError(k, "the key %q occurs two times", name)
		}
		if val.Kind != yaml.MappingNode {
			return nil, lineError(val, "the profile %q must be a mapping with the keys of \"network\"", name)
		}
		var s Spec
		if len(val.Content) > 0 {
			if err := specFields(&s)["network"](val); err != nil {
				return nil, err
			}
		}
		n := s.Network
		// A profile with no egress mode has the mode of a policy with no
		// mode.
		if n.Egress == "" {
			n.Egress = EgressInternet
		}
		if err := n.validate(); err != nil {
			return nil, lineError(val, "the profile %q: %v", name, err)
		}
		// Thus one word has one meaning in the template list, for a file
		// policy and for a user template.
		if (name == string(EgressInternet) || name == string(EgressNone)) && n.Profile() != name {
			return nil, lineError(val, "the profile %q must have the settings of the network mode %q: "+
				"no destination, and DNS only for \"internet\"", name, name)
		}
		out[name] = n
	}
	return out, nil
}

// decodeBase reads templates.base. It has the keys of the defaults, with
// no image, no network, no limit, and no storage type, and the key
// lockedEnv.
func (t *templateKey) decodeBase(v *yaml.Node) error {
	r := &t.rules
	fields := specFields(&r.Base)
	fields["image"] = func(v *yaml.Node) error {
		return lineError(v, "\"image\" is not permitted in \"templates.base\". A user template sets an image of templates.allowedImages, or it gets the image of the defaults.")
	}
	fields["network"] = func(v *yaml.Node) error {
		return lineError(v, "\"network\" is not permitted in \"templates.base\". Use templates.networkProfiles.")
	}
	fields["lockedEnv"] = func(v *yaml.Node) error {
		list, err := textList(v, "templates.base.lockedEnv")
		if err != nil {
			return err
		}
		if len(list) > maxLockedEnv {
			return lineError(v, "\"templates.base.lockedEnv\" has more than %d names", maxLockedEnv)
		}
		for i, name := range list {
			if !ValidEnvName(name) {
				return lineError(v.Content[i], "templates.base.lockedEnv: %q is not a variable name", name)
			}
			if slices.Contains(list[:i], name) {
				return lineError(v.Content[i], "templates.base.lockedEnv: %q occurs two times", name)
			}
		}
		r.LockedEnv = list
		return nil
	}
	if err := mapping(v, "\"templates.base\"", fields); err != nil {
		return err
	}
	if r.Base.Resources.Limits != nil {
		return lineError(t.base, "\"resources.limits\" is not permitted in \"templates.base\". Use templates.limits.")
	}
	// The storage type of a user template is the default of its scope, as
	// in the defaults (docs/specs/06-writable-templates.md, open item O10).
	if r.Base.Storage.Type != "" {
		return lineError(t.base, "\"storage.type\" is not permitted in \"templates.base\". A user template has the type of its scope.")
	}
	if err := r.Base.validate(maxEnvVariables); err != nil {
		return lineError(t.base, "templates.base: %v", err)
	}
	return nil
}

// finish does the checks of the key "templates" that need the defaults of
// the file, and returns the rules.
func (t *templateKey) finish(defaults Spec) (TemplateRules, error) {
	r := t.rules.Clone()
	r.Defaults = defaults.Clone()
	if t.base != nil {
		// A user template gets the defaults, then the base. Thus the two
		// together must be valid, for example with a maximum of 64
		// variables.
		merged := defaults.Clone()
		merged.Overlay(r.Base)
		if err := merged.validate(maxEnvVariables); err != nil {
			return TemplateRules{}, lineError(t.base, "templates.base with the defaults: %v", err)
		}
	}
	if _, ok := r.NetworkProfiles[r.DefaultNetworkProfile]; !ok {
		at := t.key
		if t.defaultProfile != nil {
			at = t.defaultProfile
		}
		return TemplateRules{}, lineError(at, "\"templates.defaultNetworkProfile\" must be a name of templates.networkProfiles, not %q", r.DefaultNetworkProfile)
	}
	// A user template must not get more network access than the defaults
	// with no explicit key of the administrator
	// (docs/specs/06-writable-templates.md, open item O18).
	if defaults.Network.Egress == EgressNone && t.defaultProfile == nil {
		return TemplateRules{}, lineError(t.key, "the defaults have \"network.egress: none\". Set \"templates.defaultNetworkProfile\" to select the network of the user templates.")
	}
	return r, nil
}
