package integrity

import "errors"

func ScanLongDashesString(s string) (bool, rune) {
	return false, 0
}

func ScanLongDashesFile(path string) (int, rune, error) {
	return 0, 0, errors.New("not implemented")
}
