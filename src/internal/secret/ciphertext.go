package secret

import (
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"
)

func validateCiphertextShape(ciphertext string) error {
	_, err := decodeCiphertextRecord(ciphertext)
	return err
}

func decodeCiphertextRecord(ciphertext string) (ciphertextRecord, error) {
	if ciphertext == "" {
		return ciphertextRecord{}, errors.New("ciphertext is empty")
	}
	if len(ciphertext) > maxSecretCiphertextBytes {
		return ciphertextRecord{}, fmt.Errorf("ciphertext exceeds the %d-byte limit", maxSecretCiphertextBytes)
	}
	format := ciphertextLegacy
	keyID := ""
	payload := ciphertext
	if strings.HasPrefix(ciphertext, ciphertextRecordPrefix) {
		switch {
		case strings.HasPrefix(ciphertext, ciphertextV2Prefix):
			format = ciphertextV2
			payload = strings.TrimPrefix(ciphertext, ciphertextV2Prefix)
		case strings.HasPrefix(ciphertext, ciphertextV3Prefix):
			format = ciphertextV3
			rest := strings.TrimPrefix(ciphertext, ciphertextV3Prefix)
			separator := strings.IndexByte(rest, ':')
			if separator < 0 {
				return ciphertextRecord{}, errors.New("v3 ciphertext has no key identifier separator")
			}
			keyID = rest[:separator]
			payload = rest[separator+1:]
			if len(keyID) != masterKeyIDHexBytes {
				return ciphertextRecord{}, fmt.Errorf("v3 ciphertext key identifier must be %d hexadecimal bytes", masterKeyIDHexBytes)
			}
			decodedID, err := hex.DecodeString(keyID)
			if err != nil || hex.EncodeToString(decodedID) != keyID {
				return ciphertextRecord{}, errors.New("v3 ciphertext key identifier is not canonical lowercase hexadecimal")
			}
		default:
			return ciphertextRecord{}, errors.New("ciphertext uses an unsupported record version")
		}
	}
	if payload == "" {
		return ciphertextRecord{}, errors.New("ciphertext payload is empty")
	}
	if strings.ContainsAny(payload, " \t\r\n") {
		return ciphertextRecord{}, errors.New("ciphertext base64 contains whitespace")
	}
	raw, err := base64.StdEncoding.Strict().DecodeString(payload)
	if err != nil {
		return ciphertextRecord{}, fmt.Errorf("ciphertext is not canonical standard base64: %w", err)
	}
	if base64.StdEncoding.EncodeToString(raw) != payload {
		return ciphertextRecord{}, errors.New("ciphertext base64 is not canonical")
	}
	if len(raw) < minSecretCiphertextRawBytes {
		return ciphertextRecord{}, fmt.Errorf("ciphertext is truncated (%d decoded bytes; minimum is %d)", len(raw), minSecretCiphertextRawBytes)
	}
	return ciphertextRecord{format: format, keyID: keyID, raw: raw}, nil
}

func encodeCiphertextRecord(raw []byte, format ciphertextFormat, keyIDs ...string) string {
	payload := base64.StdEncoding.EncodeToString(raw)
	switch format {
	case ciphertextV2:
		return ciphertextV2Prefix + payload
	case ciphertextV3:
		keyID := ""
		if len(keyIDs) != 0 {
			keyID = keyIDs[0]
		}
		return ciphertextV3Prefix + keyID + ":" + payload
	default:
		return payload
	}
}

func secretCiphertextAAD(format ciphertextFormat, keyID, ref string) []byte {
	domain := ciphertextV2AADDomain
	capacity := len(domain) + len(ref)
	if format == ciphertextV3 {
		domain = ciphertextV3AADDomain
		capacity += len(keyID) + 1
	}
	aad := make([]byte, 0, capacity)
	aad = append(aad, domain...)
	if format == ciphertextV3 {
		aad = append(aad, keyID...)
		aad = append(aad, 0)
	}
	aad = append(aad, ref...)
	return aad
}

func validateSecretData(data map[string]string) error {
	if data == nil {
		return errors.New("secret store map is nil")
	}
	if len(data) > maxSecretEntries {
		return fmt.Errorf("secret store exceeds the %d-entry limit", maxSecretEntries)
	}
	for ref, ciphertext := range data {
		if ref == "" || strings.TrimSpace(ref) == "" {
			return errors.New("secret store contains an empty ref")
		}
		if !utf8.ValidString(ref) {
			return errors.New("secret store contains a ref that is not valid UTF-8")
		}
		if len(ref) > maxSecretRefBytes {
			return fmt.Errorf("secret ref exceeds the %d-byte limit", maxSecretRefBytes)
		}
		if !utf8.ValidString(ciphertext) {
			return fmt.Errorf("ciphertext for ref %q is not valid UTF-8", ref)
		}
		if err := validateCiphertextShape(ciphertext); err != nil {
			return fmt.Errorf("ciphertext for ref %q is invalid: %w", ref, err)
		}
	}
	return nil
}
