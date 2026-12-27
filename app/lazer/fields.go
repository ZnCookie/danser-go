package lazer

import (
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/wieku/danser-go/app/lazer/realm"
)

// stringField reads a string/UUID identity or matching column.
//
// A legal Realm null returns ("", true, nil); a present value returns
// (s, false, nil). A missing column (errors.Is realm.ErrColumnNotFound), a
// corrupt/unsupported leaf, or a type mismatch is returned as an error.
// Callers decide whether a legal null is acceptable: requiredString rejects it
// for identities and returns errNullableHashNull for nullable hashes so callers
// skip the record, while optString tolerates absence and null for display
// columns.
func stringField(r realm.Row, field string) (string, bool, error) {
	v, err := r.Get(field)
	if err != nil {
		return "", false, err
	}
	if v.IsNull() {
		return "", true, nil
	}
	s, ok := v.String()
	if !ok {
		return "", false, fmt.Errorf("column %q is not a string/UUID value", field)
	}
	return s, false, nil
}

// errNullableHashNull marks a legal Realm null in a nullable hash column.
// Callers treat the affected record as absent and keep scanning instead of
// failing the whole enumeration.
var errNullableHashNull = errors.New("nullable hash is null")

// isNullableHashNull reports whether err marks a legal null in a nullable hash
// column that callers should skip per record.
func isNullableHashNull(err error) bool {
	return errors.Is(err, errNullableHashNull)
}

// requiredString reads a REQUIRED string/UUID column. Identity columns (ID)
// reject a legal Realm null because an empty identity cannot address a row.
// Known hash columns are nullable in existing lazer schemas: Hash, MD5Hash and
// BeatmapHash nulls return a wrapped errNullableHashNull so callers skip that
// record and continue. A null in a column whose schema is not nullable remains
// a corruption error, and non-hash nullable columns stay strict.
func requiredString(r realm.Row, field string) (string, error) {
	s, isNull, err := stringField(r, field)
	if err != nil {
		return "", err
	}
	if isNull {
		if isNullableHashField(field) {
			if attr, ok := r.ColumnAttr(field); ok && attr&realm.AttrNullable != 0 {
				return "", fmt.Errorf("column %q: %w", field, errNullableHashNull)
			}
		}
		return "", fmt.Errorf("column %q is null", field)
	}
	return s, nil
}

// isNullableHashField reports whether field is a hash/matching column that old
// lazer schemas may legally leave null. Other required strings, including
// identities and any future Icon/Grade-style required columns, stay strict.
func isNullableHashField(field string) bool {
	switch field {
	case "Hash", "MD5Hash", "BeatmapHash":
		return true
	default:
		return false
	}
}

// int64Field is the null-aware reader for a REQUIRED integer/link/timestamp
// column. A legal null returns (0, true, nil); a present value returns
// (v.I, false, nil). A missing column, decode failure, or type mismatch is an
// error. Optional numeric display columns should use optInt64.
func int64Field(r realm.Row, field string) (int64, bool, error) {
	v, err := r.Get(field)
	if err != nil {
		return 0, false, err
	}
	if v.IsNull() {
		return 0, true, nil
	}
	switch v.Kind {
	case realm.KindInt, realm.KindTimestamp, realm.KindLink:
		return v.I, false, nil
	default:
		return 0, false, fmt.Errorf("column %q is not an integer value", field)
	}
}

// absentColumn reports whether err is a structural missing-column condition.
// Optional readers treat this like a legal null: the table spec (or a
// simplified test fixture) simply does not carry the column.
func absentColumn(err error) bool {
	return errors.Is(err, realm.ErrColumnNotFound)
}

// optString reads an optional display string column. Legal nulls and absent
// columns are silent and yield ""; real decode/type errors are logged as
// warnings. Identity and matching columns must use stringField and propagate.
func optString(r realm.Row, label, field string) string {
	s, _, err := stringField(r, field)
	if err != nil {
		if !absentColumn(err) {
			log.Printf("WARNING: lazer: %s: optional column %q: %v", label, field, err)
		}
		return ""
	}
	return s
}

// optBool reads an optional display/filter bool column. Null and absent columns
// are silent false; real decode/type errors are logged as warnings.
func optBool(r realm.Row, label, field string) bool {
	v, err := r.Get(field)
	if err != nil {
		if !absentColumn(err) {
			log.Printf("WARNING: lazer: %s: optional column %q: %v", label, field, err)
		}
		return false
	}
	if v.IsNull() {
		return false
	}
	b, ok := v.Bool()
	if !ok {
		log.Printf("WARNING: lazer: %s: optional column %q is not a bool value", label, field)
		return false
	}
	return b
}

// optFloat64 reads an optional display float column. Null and absent columns are
// silent zero; real decode/type errors are logged as warnings.
func optFloat64(r realm.Row, label, field string) float64 {
	v, err := r.Get(field)
	if err != nil {
		if !absentColumn(err) {
			log.Printf("WARNING: lazer: %s: optional column %q: %v", label, field, err)
		}
		return 0
	}
	if v.IsNull() {
		return 0
	}
	f, ok := v.Float()
	if !ok {
		log.Printf("WARNING: lazer: %s: optional column %q is not a float value", label, field)
		return 0
	}
	return f
}

// optInt64 reads an optional display integer column. Legal nulls and absent
// columns are silent zero; real decode/type errors are logged as warnings.
func optInt64(r realm.Row, label, field string) int64 {
	i, _, err := int64Field(r, field)
	if err != nil {
		if !absentColumn(err) {
			log.Printf("WARNING: lazer: %s: optional column %q: %v", label, field, err)
		}
		return 0
	}
	return i
}

// optTimestamp reads an optional timestamp column. Legal nulls and absent
// columns are silent zero; real decode errors are logged as warnings.
func optTimestamp(r realm.Row, label, field string) time.Time {
	tm, _, err := r.Timestamp(field)
	if err != nil {
		if !absentColumn(err) {
			log.Printf("WARNING: lazer: %s: optional column %q: %v", label, field, err)
		}
		return time.Time{}
	}
	return tm
}

// optionalLink resolves a nullable optional link column. It returns (key, true)
// for a present link and (0, false) for a legal null or an absent column (both
// silent). Real decode/type errors are logged as warnings but not returned, so
// optional Metadata/User links stay tolerant without silently swallowing
// corrupt-column failures.
func optionalLink(r realm.Row, label, field string) (uint64, bool) {
	v, err := r.Get(field)
	if err != nil {
		if !absentColumn(err) {
			log.Printf("WARNING: lazer: %s: optional link %q: %v", label, field, err)
		}
		return 0, false
	}
	if v.IsNull() {
		return 0, false
	}
	key, ok := v.Link()
	if !ok {
		log.Printf("WARNING: lazer: %s: optional link %q is not a link value", label, field)
		return 0, false
	}
	return key, true
}
