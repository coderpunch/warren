package kube

// Helpers for the result of the test of the network plugin, which is one
// result for each runtime class (docs/specs/07-kata-microvm.md, section 6.1).

// oneClass is a policy file with one runtime class, the class "no value",
// for the tests that count test pods.
const oneClass = "policies:\n  - {id: personal, name: Personal, scope: user}\n"

// setEnforcement gives the result r to each runtime class of the list. A
// result has no problem text.
func (m *Manager) setEnforcement(r int32) {
	m.syncClasses(m.classList(), m.canaryNow())
	m.classMu.Lock()
	defer m.classMu.Unlock()
	for _, st := range m.classes {
		st.result, st.problem = r, ""
	}
}

// setClassResult gives the result r to one runtime class. A result has no
// problem text.
func (m *Manager) setClassResult(class string, r int32) {
	m.classMu.Lock()
	defer m.classMu.Unlock()
	st := m.classes[class]
	if st == nil {
		st = &classState{result: enforcementUnknown, due: m.canaryNow()}
		m.classes[class] = st
	}
	st.result, st.problem = r, ""
}

// enforcementOf returns the result of one runtime class.
func (m *Manager) enforcementOf(class string) int32 {
	m.classMu.Lock()
	defer m.classMu.Unlock()
	if st := m.classes[class]; st != nil {
		return st.result
	}
	return enforcementUnknown
}

// classProblem returns the problem text of one runtime class.
func (m *Manager) classProblem(class string) string {
	m.classMu.Lock()
	defer m.classMu.Unlock()
	if st := m.classes[class]; st != nil {
		return st.problem
	}
	return ""
}

// classRecord returns a copy of the record of one runtime class, and false
// if the class has no record.
func (m *Manager) classRecord(class string) (classState, bool) {
	m.classMu.Lock()
	defer m.classMu.Unlock()
	if st := m.classes[class]; st != nil {
		return *st, true
	}
	return classState{}, false
}
