package accounts

import "fmt"

// LoadMachines reads machines.json: the ssh names of other machines tec-h reaches. A missing file is none.
func LoadMachines() ([]string, error) {
	var m []string
	if err := load("machines.json", &m); err != nil {
		return nil, err
	}
	return m, checkMachines(m)
}

// SaveMachines writes machines.json atomically (0600) after checking every label.
func SaveMachines(m []string) error {
	if err := checkMachines(m); err != nil {
		return err
	}
	return save("machines.json", m)
}

// checkMachines keeps each label safe to pass to ssh: LabelRe (no leading "-"), not "local", no repeats.
func checkMachines(m []string) error {
	seen := map[string]bool{}
	for _, l := range m {
		switch {
		case !LabelRe.MatchString(l):
			return fmt.Errorf("machine %q: bad label", l)
		case l == "local": // data.LocalLabel, reserved for this Mac
			return fmt.Errorf("machine %q: the label is reserved", l)
		case seen[l]:
			return fmt.Errorf("machine %q is listed twice", l)
		}
		seen[l] = true
	}
	return nil
}
