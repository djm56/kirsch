package session

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"

	"github.com/djm56/kirsch/internal/projectfiles"
)

// trustFileName is the trust record's file name in the data root.
const trustFileName = "trust.json"

// TrustPath returns the path of the trust record in the data root.
func TrustPath(root string) string {
	return filepath.Join(root, trustFileName)
}

// readTrust loads the trust record: a JSON object mapping a canonical
// workspace path to that workspace's value. A value is left undecoded, so that
// rewriting the record keeps the values of other workspaces with the same
// meaning, including a value in the old format (see TrustRecord). The bytes are
// not kept: writeJSONFile re-indents each value and escapes <, > and &. A missing file is an
// empty record. A file that is unreadable or is not a JSON object returns an
// error and an empty record.
func readTrust(root string) (map[string]json.RawMessage, error) {
	records := map[string]json.RawMessage{}
	if err := readJSONFile(TrustPath(root), &records); err != nil {
		if os.IsNotExist(err) {
			return map[string]json.RawMessage{}, nil
		}
		return map[string]json.RawMessage{}, fmt.Errorf("read trust record: %w", err)
	}
	if records == nil { // a file holding the JSON value null
		records = map[string]json.RawMessage{}
	}
	return records, nil
}

// TrustRecord is what the trust file holds for one workspace.
type TrustRecord struct {
	// Manifest is the manifest recorded for the workspace, sorted by path. It is
	// empty when there is no usable record.
	Manifest projectfiles.Manifest
	// Present is true when the workspace has a record in the current format,
	// a manifest.
	Present bool
	// Legacy is true when the workspace has a value that is not a manifest, the
	// old format (a single hash string, from before amendment 116). It trusts
	// nothing, and is not an error; `kirsch trust` replaces it.
	Legacy bool
}

// LookupTrust returns the record for workspace, the canonical workspace path. A
// missing file or workspace gives the zero TrustRecord. A value that is not a
// JSON array of manifest entries, such as the old string hash, gives Legacy and
// no error: it trusts nothing and the start goes on. A record file that cannot be
// read or parsed returns an error and the zero record; nothing is trusted then.
func LookupTrust(root, workspace string) (TrustRecord, error) {
	records, err := readTrust(root)
	if err != nil {
		return TrustRecord{}, err
	}
	raw, ok := records[workspace]
	if !ok {
		return TrustRecord{}, nil
	}
	var m projectfiles.Manifest
	if err := json.Unmarshal(raw, &m); err != nil || m == nil {
		return TrustRecord{Legacy: true}, nil
	}
	for _, e := range m {
		if e.Path == "" || e.SHA256 == "" {
			return TrustRecord{Legacy: true}, nil
		}
	}
	return TrustRecord{Manifest: m.Normalized(), Present: true}, nil
}

// IsTrusted reports whether the record for workspace holds exactly current:
// the same paths with the same hashes, nothing added and nothing removed. It is
// false for an empty current (an empty covered set needs no trust, and callers
// check that first), an unknown workspace, a record in the old format, a missing
// record file, and a record file that cannot be read; in the last case err says
// why, so the caller can warn. Nothing is trusted when err is not nil.
func IsTrusted(root, workspace string, current projectfiles.Manifest) (trusted bool, err error) {
	rec, err := LookupTrust(root, workspace)
	if err != nil {
		return false, err
	}
	if len(current) == 0 || !rec.Present {
		return false, nil
	}
	return rec.Manifest.Equal(current), nil
}

// RecordTrust records manifest as trusted for workspace and replaces the trust
// record atomically: a temporary file is written beside it with mode 0600 and
// renamed into place, so a reader sees the old record or the new one. The data
// root is created with mode 0700 when it does not exist; an existing one keeps
// its mode. Other workspaces' values are written back with the same meaning but
// re-encoded (re-indented, with <, > and & escaped), not byte for byte.
//
// A record that cannot be read is replaced by one holding only this entry, which
// loses whatever the unreadable file held, and no entry from it was trusted
// anyway. It is not safe against two RecordTrust calls racing: one of the two
// entries can be lost, which leaves a workspace untrusted and never trusted by
// mistake. An empty workspace or manifest is refused.
func RecordTrust(root, workspace string, manifest projectfiles.Manifest) error {
	if workspace == "" || len(manifest) == 0 {
		return fmt.Errorf("record trust: workspace and manifest are both required")
	}
	records, _ := readTrust(root) // an unreadable record is replaced; see above
	raw, err := json.Marshal(manifest.Normalized())
	if err != nil {
		return fmt.Errorf("record trust: %w", err)
	}
	records[workspace] = raw
	if err := os.MkdirAll(root, 0o700); err != nil {
		return fmt.Errorf("create state root: %w", err)
	}
	if err := writeJSONFile(TrustPath(root), records); err != nil {
		return fmt.Errorf("write trust record: %w", err)
	}
	return nil
}
