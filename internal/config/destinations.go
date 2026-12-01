package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/metalsp0rk/pi-docscan/internal/dest"
)

func rejectIfRawNameSet(errs *[]FieldError, field, key string, ptr any) {
	// ptr is a non-nil pointer or a non-empty slice; the caller guarantees
	// the second argument names the YAML key for the error message.
	set := false
	switch v := ptr.(type) {
	case *bool:
		set = v != nil
	case *string:
		set = v != nil
	case *int:
		set = v != nil
	case *float64:
		set = v != nil
	case *uint32:
		set = v != nil
	case []int:
		set = len(v) > 0
	}
	if set {
		*errs = append(*errs, fieldErr(field, fmt.Sprintf("%s is not valid for this destination type", key)))
	}
}

func destCommon(raw rawDestination, idx int) (string, DestinationType, []FieldError) {
	var errs []FieldError
	field := fmt.Sprintf("destinations[%d]", idx)
	name := ""
	if raw.Name == nil || strings.TrimSpace(*raw.Name) == "" {
		errs = append(errs, fieldErr(field+".name", "is required"))
	} else {
		name = strings.TrimSpace(*raw.Name)
	}
	var dtype DestinationType
	if raw.Type == nil || strings.TrimSpace(*raw.Type) == "" {
		errs = append(errs, fieldErr(field+".type", "is required"))
	} else {
		dtype = DestinationType(strings.TrimSpace(*raw.Type))
		if dtype != DestinationPaperless && dtype != DestinationSFTP && dtype != DestinationPath {
			errs = append(errs, fieldErr(field+".type", fmt.Sprintf("must be one of paperless, sftp, path; got %q", *raw.Type)))
			dtype = ""
		}
	}
	return name, dtype, errs
}

func baseURLValid(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("must be a valid URL: %v", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("must be an http or https URL")
	}
	if u.Host == "" {
		return "", fmt.Errorf("must include a host")
	}
	if u.Path == "/" {
		return "", fmt.Errorf("must not have a trailing slash")
	}
	if u.Path != "" {
		return "", fmt.Errorf("must not have a path")
	}
	if u.RawQuery != "" {
		return "", fmt.Errorf("must not have a query string")
	}
	if u.Fragment != "" {
		return "", fmt.Errorf("must not have a fragment")
	}
	return raw, nil
}

func validateBaseURL(errs *[]FieldError, field, raw string) string {
	if raw == "" {
		*errs = append(*errs, fieldErr(field, "is required"))
		return ""
	}
	if strings.HasSuffix(raw, "/") {
		*errs = append(*errs, fieldErr(field, "must not have a trailing slash"))
		return ""
	}
	clean, err := baseURLValid(raw)
	if err != nil {
		*errs = append(*errs, fieldErr(field, err.Error()))
		return ""
	}
	return clean
}

func validateTitleTemplate(errs *[]FieldError, field, title string) string {
	if title == "" {
		*errs = append(*errs, fieldErr(field, "is required"))
		return ""
	}
	if _, err := dest.ParseTemplate(dest.TemplateTitle, title); err != nil {
		*errs = append(*errs, fieldErr(field, err.Error()))
		return ""
	}
	return title
}

func validatePathTemplate(errs *[]FieldError, field, path string) string {
	if path == "" {
		*errs = append(*errs, fieldErr(field, "is required"))
		return ""
	}
	if _, err := dest.ParseTemplate(dest.TemplatePath, path); err != nil {
		*errs = append(*errs, fieldErr(field, err.Error()))
		return ""
	}
	return path
}

func customFieldsValid(s string) error {
	var v any
	if err := json.Unmarshal([]byte(s), &v); err != nil {
		return fmt.Errorf("must be valid JSON: %v", err)
	}
	switch v.(type) {
	case []any:
		return nil
	case map[string]any:
		return nil
	}
	return fmt.Errorf("must be a JSON array or object")
}

func validateBaseURLAndTags(raw rawDestination, field string, errs *[]FieldError) (string, []int) {
	if raw.BaseURL == nil {
		*errs = append(*errs, fieldErr(field+".base_url", "is required"))
	}
	base := ""
	if raw.BaseURL != nil {
		base = validateBaseURL(errs, field+".base_url", strings.TrimSpace(*raw.BaseURL))
	}
	for i, tag := range raw.Tags {
		if tag < 0 {
			*errs = append(*errs, fieldErr(fmt.Sprintf("%s.tags[%d]", field, i), "must be >= 0"))
		}
	}
	return base, append([]int(nil), raw.Tags...)
}

func validatePaperlessOptional(raw rawDestination, field string, errs *[]FieldError) (*string, *uint32, bool) {
	var customFields *string
	listPairs := []struct {
		id    *int
		label string
	}{
		{raw.Correspondent, "correspondent"},
		{raw.DocumentType, "document_type"},
		{raw.StoragePath, "storage_path"},
	}
	for _, pair := range listPairs {
		if pair.id != nil && *pair.id < 0 {
			*errs = append(*errs, fieldErr(field+"."+pair.label, "must be >= 0"))
		}
	}
	if raw.CustomFields != nil {
		if err := customFieldsValid(*raw.CustomFields); err != nil {
			*errs = append(*errs, fieldErr(field+".custom_fields", err.Error()))
		} else {
			customFields = raw.CustomFields
		}
	}
	return customFields, raw.ArchiveSerialNumber, raw.TLSInsecure != nil && *raw.TLSInsecure
}

func validateTitle(raw rawDestination, field string, errs *[]FieldError) string {
	if raw.Title == nil {
		return DefaultTitleTemplate
	}
	return validateTitleTemplate(errs, field+".title", strings.TrimSpace(*raw.Title))
}

func validatePaperless(raw rawDestination, idx int, name string, errs *[]FieldError) Destination {
	field := fmt.Sprintf("destinations[%d]", idx)
	d := Destination{Name: name, Type: DestinationPaperless}

	rejectIfRawNameSet(errs, field, "host", raw.Host)
	rejectIfRawNameSet(errs, field, "port", raw.Port)
	rejectIfRawNameSet(errs, field, "user", raw.User)
	rejectIfRawNameSet(errs, field, "key_path", raw.KeyPath)
	rejectIfRawNameSet(errs, field, "password_env", raw.PasswordEnv)
	rejectIfRawNameSet(errs, field, "passphrase_env", raw.PassphraseEnv)
	rejectIfRawNameSet(errs, field, "path", raw.Path)
	rejectIfRawNameSet(errs, field, "known_hosts", raw.KnownHosts)
	rejectIfRawNameSet(errs, field, "require_mount", raw.RequireMount)

	d.BaseURL, d.Tags = validateBaseURLAndTags(raw, field, errs)
	d.Correspondent = raw.Correspondent
	d.DocumentType = raw.DocumentType
	d.StoragePath = raw.StoragePath

	d.CustomFields, d.ArchiveSerialNumber, d.TLSInsecure = validatePaperlessOptional(raw, field, errs)
	d.Title = validateTitle(raw, field, errs)
	return d
}

func sftpIdentity(raw rawDestination, field string, errs *[]FieldError) (string, int, string) {
	host := ""
	if raw.Host == nil || strings.TrimSpace(*raw.Host) == "" {
		*errs = append(*errs, fieldErr(field+".host", "is required"))
	} else {
		h := strings.TrimSpace(*raw.Host)
		if strings.ContainsAny(h, " \t/") {
			*errs = append(*errs, fieldErr(field+".host", "must not contain whitespace or '/'"))
		} else {
			host = h
		}
	}
	port := 22
	if raw.Port != nil {
		if *raw.Port < 1 || *raw.Port > 65535 {
			*errs = append(*errs, fieldErr(field+".port", fmt.Sprintf("must be between 1 and 65535; got %d", *raw.Port)))
			port = 0
		} else {
			port = *raw.Port
		}
	}
	user := ""
	if raw.User == nil || strings.TrimSpace(*raw.User) == "" {
		*errs = append(*errs, fieldErr(field+".user", "is required"))
	} else {
		user = strings.TrimSpace(*raw.User)
	}
	return host, port, user
}

func sftpOptional(raw rawDestination, field string, errs *[]FieldError) (string, string, string, string, string) {
	keyPath := ""
	if raw.KeyPath != nil {
		p := strings.TrimSpace(*raw.KeyPath)
		if p == "" {
			*errs = append(*errs, fieldErr(field+".key_path", "must not be empty"))
		} else {
			keyPath = p
		}
	}
	passwordEnv := DefaultPasswordEnv
	if raw.PasswordEnv != nil {
		pw := strings.TrimSpace(*raw.PasswordEnv)
		if pw == "" {
			*errs = append(*errs, fieldErr(field+".password_env", "must not be empty"))
			passwordEnv = ""
		} else if !validEnvName(pw) {
			*errs = append(*errs, fieldErr(field+".password_env", fmt.Sprintf("must be a valid environment variable name, got %q", pw)))
			passwordEnv = ""
		} else {
			passwordEnv = pw
		}
	}
	passphraseEnv := ""
	if raw.PassphraseEnv != nil {
		ph := strings.TrimSpace(*raw.PassphraseEnv)
		if ph == "" {
			*errs = append(*errs, fieldErr(field+".passphrase_env", "must not be empty"))
		} else if !validEnvName(ph) {
			*errs = append(*errs, fieldErr(field+".passphrase_env", fmt.Sprintf("must be a valid environment variable name, got %q", ph)))
		} else {
			passphraseEnv = ph
		}
	}
	path := ""
	if raw.Path == nil {
		*errs = append(*errs, fieldErr(field+".path", "is required"))
	} else {
		path = validatePathTemplate(errs, field+".path", strings.TrimSpace(*raw.Path))
	}
	knownHosts := DefaultKnownHosts
	if raw.KnownHosts != nil {
		kh := strings.TrimSpace(*raw.KnownHosts)
		if kh == "" {
			*errs = append(*errs, fieldErr(field+".known_hosts", "must not be empty"))
			knownHosts = ""
		} else {
			knownHosts = kh
		}
	}
	return keyPath, passwordEnv, passphraseEnv, path, knownHosts
}

func validateSFTP(raw rawDestination, idx int, name string, errs *[]FieldError) Destination {
	field := fmt.Sprintf("destinations[%d]", idx)
	d := Destination{Name: name, Type: DestinationSFTP}

	rejectIfRawNameSet(errs, field, "base_url", raw.BaseURL)
	rejectIfRawNameSet(errs, field, "tags", raw.Tags)
	rejectIfRawNameSet(errs, field, "correspondent", raw.Correspondent)
	rejectIfRawNameSet(errs, field, "document_type", raw.DocumentType)
	rejectIfRawNameSet(errs, field, "storage_path", raw.StoragePath)
	rejectIfRawNameSet(errs, field, "title", raw.Title)
	rejectIfRawNameSet(errs, field, "tls_insecure", raw.TLSInsecure)
	rejectIfRawNameSet(errs, field, "custom_fields", raw.CustomFields)
	rejectIfRawNameSet(errs, field, "archive_serial_number", raw.ArchiveSerialNumber)
	rejectIfRawNameSet(errs, field, "require_mount", raw.RequireMount)

	d.Host, d.Port, d.User = sftpIdentity(raw, field, errs)
	d.KeyPath, d.PasswordEnv, d.PassphraseEnv, d.Path, d.KnownHosts = sftpOptional(raw, field, errs)
	return d
}

func validatePathDest(raw rawDestination, idx int, name string, errs *[]FieldError) Destination {
	field := fmt.Sprintf("destinations[%d]", idx)
	d := Destination{Name: name, Type: DestinationPath}

	rejectIfRawNameSet(errs, field, "base_url", raw.BaseURL)
	rejectIfRawNameSet(errs, field, "tags", raw.Tags)
	rejectIfRawNameSet(errs, field, "correspondent", raw.Correspondent)
	rejectIfRawNameSet(errs, field, "document_type", raw.DocumentType)
	rejectIfRawNameSet(errs, field, "storage_path", raw.StoragePath)
	rejectIfRawNameSet(errs, field, "title", raw.Title)
	rejectIfRawNameSet(errs, field, "tls_insecure", raw.TLSInsecure)
	rejectIfRawNameSet(errs, field, "custom_fields", raw.CustomFields)
	rejectIfRawNameSet(errs, field, "archive_serial_number", raw.ArchiveSerialNumber)
	rejectIfRawNameSet(errs, field, "host", raw.Host)
	rejectIfRawNameSet(errs, field, "port", raw.Port)
	rejectIfRawNameSet(errs, field, "user", raw.User)
	rejectIfRawNameSet(errs, field, "key_path", raw.KeyPath)
	rejectIfRawNameSet(errs, field, "password_env", raw.PasswordEnv)
	rejectIfRawNameSet(errs, field, "passphrase_env", raw.PassphraseEnv)
	rejectIfRawNameSet(errs, field, "known_hosts", raw.KnownHosts)

	if raw.Path == nil {
		*errs = append(*errs, fieldErr(field+".path", "is required"))
	} else {
		d.Path = validatePathTemplate(errs, field+".path", strings.TrimSpace(*raw.Path))
	}
	// The mountpoint guard is on unless the operator explicitly turns it
	// off for a bind mount (issue #32).
	d.RequireMount = raw.RequireMount == nil || *raw.RequireMount
	return d
}

func buildDestination(raw rawDestination, idx int) (Destination, []FieldError) {
	name, dtype, errs := destCommon(raw, idx)
	d := Destination{Name: name, Type: dtype}
	if dtype == DestinationPaperless {
		d = validatePaperless(raw, idx, name, &errs)
	} else if dtype == DestinationSFTP {
		d = validateSFTP(raw, idx, name, &errs)
	} else if dtype == DestinationPath {
		d = validatePathDest(raw, idx, name, &errs)
	}
	return d, errs
}

func validEnvName(s string) bool {
	if len(s) == 0 {
		return false
	}
	for i, r := range s {
		if !('A' <= r && r <= 'Z' || 'a' <= r && r <= 'z' || r == '_' || i > 0 && '0' <= r && r <= '9') {
			return false
		}
	}
	return true
}
