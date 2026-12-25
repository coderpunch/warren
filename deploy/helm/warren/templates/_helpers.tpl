{{/*
The two labels of the warren pod. Each object of the chart has them. The
Deployment, the Services, and the NetworkPolicy select the pod with them,
and warren gets them in the variable WARREN_POD_LABELS.
*/}}
{{- define "warren.labels" -}}
app.kubernetes.io/name: warren
app.kubernetes.io/instance: {{ .Release.Name | quote }}
{{- end }}

{{/*
The image reference of the warren container. The first rule that applies
gives it: image.digest, image.tag, the image digest of the release in
Chart.yaml, and appVersion as the tag.
*/}}
{{- define "warren.image" -}}
{{- $releaseDigest := index (.Chart.Annotations | default dict) "warren.coderpunch.io/image-digest" | default "" -}}
{{- if .Values.image.digest -}}
{{ .Values.image.repository }}@{{ .Values.image.digest }}
{{- else if .Values.image.tag -}}
{{ .Values.image.repository }}:{{ .Values.image.tag }}
{{- else if $releaseDigest -}}
{{ .Values.image.repository }}@{{ $releaseDigest }}
{{- else -}}
{{ .Values.image.repository }}:{{ .Chart.AppVersion }}
{{- end -}}
{{- end }}

{{/*
The name of the ConfigMap with the policy file.
*/}}
{{- define "warren.policyConfigMap" -}}
{{- if .Values.existingPolicyConfigMap -}}
{{ .Values.existingPolicyConfigMap }}
{{- else -}}
{{ .Release.Name }}-policies
{{- end -}}
{{- end }}

{{/*
The user templates (docs/specs/06-writable-templates.md, section 7.1, and
docs/specs/02-helm-chart-and-image.md, section 4.9). "warren.userTemplates"
is the switch templates.enabled of the value policies. It is "true" or
"false", and "false" when the key is absent. The chart cannot read a policy
file that it does not make: with existingPolicyConfigMap, the value
templates.rbac gives the switch. "warren.templatesRBAC" is "true" when the
Role has the rule for the ConfigMaps. The pod annotation
warren.coderpunch.io/user-templates has the value of "warren.userTemplates":
a change of it makes a new warren pod, which reads the switch at its start.
*/}}
{{- define "warren.userTemplates" -}}
{{- $rbac := (.Values.templates | default dict).rbac -}}
{{- if .Values.existingPolicyConfigMap -}}
{{- and (kindIs "bool" $rbac) $rbac -}}
{{- else -}}
{{- $templates := index (.Values.policies | default dict) "templates" -}}
{{- $enabled := false -}}
{{- if kindIs "map" $templates -}}
{{- $enabled = index $templates "enabled" -}}
{{- end -}}
{{- and (kindIs "bool" $enabled) $enabled -}}
{{- end -}}
{{- end }}

{{- define "warren.templatesRBAC" -}}
{{- $rbac := (.Values.templates | default dict).rbac -}}
{{- if kindIs "bool" $rbac -}}
{{- $rbac -}}
{{- else -}}
{{- include "warren.userTemplates" . -}}
{{- end -}}
{{- end }}

{{/*
A time of the limits values. The caller examines null with kindIs "invalid":
"if" and "default" see 0 as empty. The text 0 and the number 0 give "0".
*/}}
{{- define "warren.time" -}}
{{- toString . | quote -}}
{{- end }}

{{/*
A count of the limits values or a port of network.dnsPorts, in decimal form
with no exponent. Helm gives a number of a values file the type float64. A
float64 holds each whole number up to 2^53 with no loss, and int64 then
gives the decimal form. The template writes each other value as text, with
no change: "int64" makes 0 from a text, 0 or 1 from a boolean, and removes
the decimal part of a fraction, and the binary reads 0 as "no limit". Thus
with --skip-schema-validation, the binary refuses a wrong value at its
start.
*/}}
{{- define "warren.count" -}}
{{- if and (kindIs "float64" .) (eq (floor .) .) (le . 9007199254740992.0) (ge . -9007199254740992.0) -}}
{{- int64 . | toString -}}
{{- else -}}
{{- toString . -}}
{{- end -}}
{{- end }}

{{/*
The environment variables that the chart writes, as a YAML list. Each value
of the chart sets a WARREN_ variable, not an argument, so that an item of
extraArgs has priority (cmd/warren/main.go, parseFlags). The template
"warren.validate" reads the names of this list.
*/}}
{{- define "warren.env" -}}
- name: WARREN_POD_LABELS
  value: {{ printf "app.kubernetes.io/name=warren,app.kubernetes.io/instance=%s" .Release.Name | quote }}
- name: WARREN_POD_NAME
  valueFrom:
    fieldRef:
      fieldPath: metadata.name
- name: WARREN_SANDBOX_NAMESPACE
  value: {{ .Values.sandboxNamespace.name | quote }}
- name: WARREN_API_KEY_FILE
  value: {{ printf "/etc/warren/key/%s" .Values.connectionKey.existingSecret.key | quote }}
- name: WARREN_POLICY_FILE
  value: /etc/warren/policies/policies.yaml
{{- if .Values.tls.existingSecret }}
- name: WARREN_TLS_CERT_FILE
  value: /etc/warren/tls/tls.crt
- name: WARREN_TLS_KEY_FILE
  value: /etc/warren/tls/tls.key
{{- end }}
{{- if .Values.sandboxImage }}
- name: WARREN_SANDBOX_IMAGE
  value: {{ .Values.sandboxImage | quote }}
{{- end }}
{{- /*
"limits: null" and "network: null" in a values file remove the map. The
defaults of the binary then apply.
*/}}
{{- $limits := .Values.limits | default dict }}
{{- $network := .Values.network | default dict }}
{{- range $name, $variable := dict "idleTimeout" "WARREN_IDLE_TIMEOUT" "maxLifetime" "WARREN_MAX_LIFETIME" "startTimeout" "WARREN_START_TIMEOUT" "volumeDeleteDelay" "WARREN_VOLUME_DELETE_DELAY" }}
{{- $value := index $limits $name }}
{{- if not (kindIs "invalid" $value) }}
- name: {{ $variable }}
  value: {{ include "warren.time" $value }}
{{- end }}
{{- end }}
{{- range $name, $variable := dict "maxSandboxesPerUser" "WARREN_MAX_SANDBOXES_PER_USER" "maxSandboxes" "WARREN_MAX_SANDBOXES" "maxVolumesPerUser" "WARREN_MAX_VOLUMES_PER_USER" "maxVolumes" "WARREN_MAX_VOLUMES" }}
{{- $value := index $limits $name }}
{{- if not (kindIs "invalid" $value) }}
- name: {{ $variable }}
  value: {{ include "warren.count" $value | quote }}
{{- end }}
{{- end }}
{{- range $name, $variable := dict "egressBlockedCIDRs" "WARREN_EGRESS_BLOCKED_CIDRS" "dnsCIDRs" "WARREN_DNS_CIDRS" "acceptedNetworkPolicies" "WARREN_ACCEPTED_NETWORK_POLICIES" }}
{{- $value := index $network $name }}
{{- if $value }}
- name: {{ $variable }}
  value: {{ join "," $value | quote }}
{{- end }}
{{- end }}
{{- with $network.dnsPorts }}
{{- $ports := list }}
{{- range . }}
{{- $ports = append $ports (include "warren.count" .) }}
{{- end }}
- name: WARREN_DNS_PORTS
  value: {{ join "," $ports | quote }}
{{- end }}
{{- with $network.dnsNamespace }}
- name: WARREN_DNS_NAMESPACE
  value: {{ . | quote }}
{{- end }}
{{- with $network.dnsPodLabels }}
{{- $dnsPodLabels := . }}
{{- $labels := list }}
{{- range $key := keys . | sortAlpha }}
{{- $labels = append $labels (printf "%s=%s" $key (index $dnsPodLabels $key)) }}
{{- end }}
- name: WARREN_DNS_POD_LABELS
  value: {{ join "," $labels | quote }}
{{- end }}
- name: WARREN_LOG_LEVEL
  value: {{ .Values.logLevel | quote }}
{{- end }}

{{/*
A label selector "has an entry" when matchLabels has one key or more, or
matchExpressions has one item or more. Kubernetes gives a selector with no
entry the meaning "all". The result is the text "true" or no text.
*/}}
{{- define "warren.hasEntry" -}}
{{- if kindIs "map" . -}}
{{- $labels := index . "matchLabels" -}}
{{- $expressions := index . "matchExpressions" -}}
{{- if or (and (kindIs "map" $labels) (gt (len $labels) 0)) (and (kindIs "slice" $expressions) (gt (len $expressions) 0)) -}}
true
{{- end -}}
{{- end -}}
{{- end }}

{{/*
Fail when a map of the policy file has the name "true" or "false". Helm
reads a name such as Y, N, on, or no with no quotation marks as a boolean
value, and warren would get a different name. "map" is the map, "key" and
"place" tell where it is in the message, and "kind" is what a name of the
map is.
*/}}
{{- define "warren.validateNames" -}}
{{- if kindIs "map" .map -}}
{{- $top := . -}}
{{- range $name := list "false" "true" -}}
{{- if hasKey $top.map $name -}}
{{- fail (printf "The %s map of %s has a %s with the name %q. Helm reads a name such as Y, N, YES, NO, ON, or OFF with no quotation marks as true or false. Put the name in quotation marks, or use existingPolicyConfigMap." $top.key $top.place $top.kind $name) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
warren.validateNames for each podLabels map of a "network" setting. "place"
is the place of the setting in the message.
*/}}
{{- define "warren.validateNetwork" -}}
{{- if kindIs "map" .network -}}
{{- $place := .place -}}
{{- $allow := index .network "allow" -}}
{{- if kindIs "slice" $allow -}}
{{- range $allow -}}
{{- if kindIs "map" . -}}
{{- include "warren.validateNames" (dict "key" "podLabels" "place" $place "kind" "label" "map" (index . "podLabels")) -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end -}}
{{- end }}

{{/*
warren.validateNames for each map of a policy, of "defaults", or of
"templates.base" whose names the administrator selects. "place" is the place
of the policy in the message.
*/}}
{{- define "warren.validatePolicy" -}}
{{- if kindIs "map" .policy -}}
{{- include "warren.validateNames" (dict "key" "env" "place" .place "kind" "variable" "map" (index .policy "env")) -}}
{{- include "warren.validateNames" (dict "key" "nodeSelector" "place" .place "kind" "label" "map" (index .policy "nodeSelector")) -}}
{{- include "warren.validateNetwork" (dict "place" .place "network" (index .policy "network")) -}}
{{- end -}}
{{- end }}

{{/*
All fail conditions of the chart, in a fixed sequence. Thus each render with
the same values fails with the same message. The Deployment template
includes this template. The conditions are "fail" calls, and not rules of
the schema, because the flag --skip-schema-validation turns the schema off.
*/}}
{{- define "warren.validate" -}}
{{- if eq .Values.sandboxNamespace.name .Release.Namespace }}
{{- fail (printf "sandboxNamespace.name is the release namespace %q. Warren does not start in its own namespace. Set sandboxNamespace.name to a different namespace." .Release.Namespace) }}
{{- end }}
{{- if not .Values.connectionKey.existingSecret.name }}
{{- fail (printf "Set connectionKey.existingSecret.name to the name of the Secret with the connection key. The chart makes no Secret for the key. This command makes the Secret: kubectl -n %s create secret generic warren-key --from-literal=key=\"$(openssl rand -hex 32)\"" .Release.Namespace) }}
{{- end }}
{{- $written := list }}
{{- range include "warren.env" . | fromYamlArray }}
{{- $written = append $written .name }}
{{- end }}
{{- range .Values.extraEnv }}
{{- if has .name $written }}
{{- fail (printf "extraEnv has the variable %s. The chart writes this variable. Remove the item from extraEnv, and use the value of the chart or an item of extraArgs." .name) }}
{{- end }}
{{- end }}
{{- $rbac := (.Values.templates | default dict).rbac }}
{{- if and (not .Values.existingPolicyConfigMap) (eq (include "warren.userTemplates" .) "true") (kindIs "bool" $rbac) (not $rbac) }}
{{- fail "policies has templates.enabled: true, and templates.rbac is false. Warren needs the permission for the ConfigMaps of the user templates, and it does not start without it. Set templates.rbac to true or null, or remove templates.enabled from policies." }}
{{- end }}
{{- if and (not .Values.existingPolicyConfigMap) (kindIs "map" .Values.policies) }}
{{- include "warren.validatePolicy" (dict "place" "policies.defaults" "policy" (index .Values.policies "defaults")) }}
{{- $items := index .Values.policies "policies" }}
{{- if kindIs "slice" $items }}
{{- range $items }}
{{- if kindIs "map" . }}
{{- include "warren.validatePolicy" (dict "place" (printf "the policy %v" (index . "id")) "policy" .) }}
{{- end }}
{{- end }}
{{- end }}
{{- $templates := index .Values.policies "templates" }}
{{- if kindIs "map" $templates }}
{{- include "warren.validatePolicy" (dict "place" "policies.templates.base" "policy" (index $templates "base")) }}
{{- $profiles := index $templates "networkProfiles" }}
{{- include "warren.validateNames" (dict "key" "networkProfiles" "place" "policies.templates" "kind" "profile" "map" $profiles) }}
{{- if kindIs "map" $profiles }}
{{- range $name, $profile := $profiles }}
{{- include "warren.validateNetwork" (dict "place" (printf "the network profile %s" $name) "network" $profile) }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
{{- if .Values.networkPolicy.enabled }}
{{- if not (and (include "warren.hasEntry" .Values.openWebUI.namespaceSelector) (include "warren.hasEntry" .Values.openWebUI.podSelector)) }}
{{- fail "Set openWebUI.namespaceSelector and openWebUI.podSelector. Each selector must have one label or one expression or more. The network policy of warren permits port 8080 only for these pods. To make no network policy, set networkPolicy.enabled to false." }}
{{- end }}
{{- range (.Values.metrics | default dict).allowFrom }}
{{- if not (and (kindIs "map" .) (or (hasKey . "podSelector") (hasKey . "namespaceSelector") (hasKey . "ipBlock"))) }}
{{- fail "An item of metrics.allowFrom has none of the keys podSelector, namespaceSelector, and ipBlock. Give each item one of these keys." }}
{{- end }}
{{- if or (and (hasKey . "podSelector") (not (include "warren.hasEntry" .podSelector))) (and (hasKey . "namespaceSelector") (not (include "warren.hasEntry" .namespaceSelector))) }}
{{- fail "An item of metrics.allowFrom has a podSelector or a namespaceSelector with no entry. Such a selector selects all pods or all namespaces. Give the selector one label or one expression or more." }}
{{- end }}
{{- end }}
{{- end }}
{{- end }}
