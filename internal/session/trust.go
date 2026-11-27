package session

import (
	"fmt"
	"os"
	"path/filepath"
)

// trustFileName is the trust record's file name in the data root.
const trustFileName = "trust.json"

// TrustPath returns the path of the trust record in the data root.
func TrustPath(root string) string {
	return filepath.Join(root, trustFileName)
}

// readTrust loads the trust record: a JSON object mapping a canonical
// workspace path to the SHA-256 (lower-case hex) of the project config file the
// operator trusted for it. A missing file is an empty record. A file that is
// unreadable or is not that object returns an error and an empty record.
func readTrust(root string) (map[string]string, error) {
	records := map[string]string{}
	if err := readJSONFile(TrustPath(root), &records); err != nil {
		if os.IsNotExist(err) {
			return map[string]string{}, nil
		}
		return map[string]string{}, fmt.Errorf("read trust record: %w", err)
	}
	if records == nil { // a file holding the JSON value null
		records = map[string]string{}
	}
	return records, nil
}

// IsTrusted reports whether the trust record holds sha256 for workspace, the
// canonical workspace path. It is false for an empty sha256, an unknown
// workspace, a different hash, a missing record, and a record that cannot be
// read; in the last case err says why, so the caller can warn. Nothing is
// trusted when err is not nil.
func IsTrusted(root, workspace, sha256 string) (trusted bool, err error) {
	records, err := readTrust(root)
	if err != nil {
		return false, err
	}
	return sha256 != "" && records[workspace] == sha256, nil
}

// RecordTrust records sha256 as trusted for workspace and replaces the trust
// record atomically: a temporary file is written beside it with mode 0600 and
// renamed into place, so a reader sees the old record or the new one. The data
// root is created with mode 0700 when it does not exist; an existing one keeps
// its mode.
//
// A record that cannot be read is replaced by one holding only this entry, which
// loses whatever the unreadable file held, and no entry from it was trusted
// anyway. It is not safe against two RecordTrust calls racing: one of the two
// entries can be lost, which leaves a workspace untrusted and never trusted by
// mistake. An empty workspace or sha256 is refused.
func RecordTrust(root, workspace, sha256 string) error {
	if workspace == "" || sha256 == "" {
		return fmt.Errorf("record trust: workspace and hash are both required")
	}
	records, _ := readTrust(root) // an unreadable record is replaced; see above
	records[workspace] = sha256
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("create state root: %w", err)
	}
	if err := writeJSONFile(TrustPath(root), records); err != nil {
		return fmt.Errorf("write trust record: %w", err)
	}
	return nil
}
