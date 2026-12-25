package template

// The texts for a client (docs/specs/06-writable-templates.md, section
// 5.6). Each text is a constant, or a constant with a value of the template
// rules or with the name of a variable that has the correct form. A text
// never has a value of a request, and never a text of Kubernetes. A text
// has a maximum of 256 bytes.

// Fixed texts for the conditions that are not a field error.
const (
	TextNotReady    = "The server starts. Try again in a short time."
	TextBody        = "The body must be a JSON object of a maximum of 256 KiB."
	TextID          = "The ID of the terminal must be a UUID in lower-case letters."
	TextNotFound    = "Template not found"
	TextHeld        = "Warren cannot read this terminal. Tell an administrator."
	TextExists      = "A terminal with this ID exists."
	TextObjects     = "Sandboxes or volumes of a previous terminal with this ID exist. Tell an administrator."
	TextMaximum     = "The server has the maximum number of terminals. Delete one, or ask an administrator."
	TextScopeChange = "The scope cannot change while the terminal has instances. Delete the instances first."
	TextConflict    = "The terminal changed at the same time. Try again."
	TextWrite       = "Warren cannot save the terminal. Try again later."
	// TextBlocked is the text of a refused start of a blocked template for
	// a user of the sandbox. It does not name the field: a user with only
	// the Read permission cannot correct the template.
	TextBlocked = "This terminal cannot start. Its settings do not agree with the rules of the server."
)

// BlockedText is the text of a refused start of a blocked template for a
// management call: TextBlocked, one space, and the text of the violation
// in the form "<field>: <text>". blocked is the value of Policy.Blocked.
func BlockedText(blocked string) string { return TextBlocked + " " + blocked }

// Texts of a field error. Each text comes after "<field>: ".
const (
	textWrongType     = "the value has the wrong type"
	textName          = "the name must have 1 to 128 bytes, no white space at the start or the end, and no control character"
	textScopes        = "the server permits these scopes: "
	textNoImage       = "the server permits no image for a terminal of a user. Use the default image."
	textImage         = "the server does not permit this image"
	textNumberForm    = "the value is not a number of the correct form"
	textProfile       = "the server does not have this network profile"
	textEnvMaximum    = "the maximum is 64 variables and 32 KiB"
	textEnvName       = "a variable name is not correct"
	textExecTimeout   = "OPEN_TERMINAL_EXECUTE_TIMEOUT must be a number of seconds from 1 to 300"
	maxNameInText     = 64
	theVariable       = "the variable "
	aVariable         = "a variable"
	textReservedAfter = ". The server reserves it."
	textLockedAfter   = ". An administrator set it."
)

// violation makes the violation of a field.
func violation(field, text string) *Violation {
	return &Violation{Field: field, Text: field + ": " + text}
}

// rangeText is the text for a value below the minimum or above the
// maximum.
func rangeText(minimum, maximum string) string {
	return "the value must be from " + minimum + " to " + maximum
}

// variable gives the words for one variable in a text. The name of a
// variable has the correct form (policy.ValidEnvName) when the caller gets
// here. A name of more than 64 bytes is not in the text.
func variable(name string) string {
	if len(name) > maxNameInText {
		return aVariable
	}
	return theVariable + name
}

func reservedText(name string) string {
	return "a terminal cannot set " + variable(name) + textReservedAfter
}

func lockedText(name string) string {
	return "a terminal cannot set " + variable(name) + textLockedAfter
}

func valueText(name string) string {
	return "the value of " + variable(name) + " is not correct. The maximum is 16 KiB."
}
