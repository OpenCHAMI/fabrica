// Copyright © 2025 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

// Package codegen provides code generation for REST API resources.
//
// This package generates consistent CRUD operations, storage, and client code
// for all resource types. The goal is to eliminate boilerplate while maintaining
// type safety and consistency across the API.
//
// Architecture:
//   - Templates define the code patterns
//   - ResourceMetadata describes each resource type
//   - Generator applies templates to metadata
//   - Output is formatted Go code
//
// Usage:
//
//	generator := NewGenerator(outputDir, packageName, modulePath)
//	generator.RegisterResource(&myresource.MyResource{})
//	generator.GenerateAll()
//
// Generated artifacts:
//   - REST API handlers (CRUD operations)
//   - Storage operations (file-based or Ent persistence)
//   - HTTP client library
//   - Request/response models
//   - Route registration
//   - Middleware (validation, versioning, conditional requests)
//
// Customization:
//   - Edit templates to change generated code patterns
//   - Implement custom middleware for authorization
//   - Override storage methods for custom behavior
package codegen

import (
	"bytes"
	"embed"
	"fmt"
	"go/format"
	"go/token"
	"os"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"text/template"
	"time"

	"github.com/openchami/fabrica/internal/constants"
	"github.com/openchami/fabrica/internal/resourcepath"
	"github.com/openchami/fabrica/pkg/annotations"
	"github.com/openchami/fabrica/pkg/validation"
	"golang.org/x/text/cases"
	"golang.org/x/text/language"
	"gopkg.in/yaml.v3"
)

//go:embed templates/**
var embeddedTemplates embed.FS

// DefaultOpenAPIServerURL is used when a project does not configure an
// OpenAPI server URL.
const DefaultOpenAPIServerURL = "http://localhost:8080"

// GetEmbeddedTemplates returns the embedded template filesystem
// This allows other packages (like cmd/fabrica/init.go) to access init templates
func GetEmbeddedTemplates() embed.FS {
	return embeddedTemplates
}

// SchemaVersion represents a specific version of a resource schema
type SchemaVersion struct {
	Version    string   // e.g., "v1", "v2beta1"
	IsDefault  bool     // Whether this is the default/storage version
	Stability  string   // "stable", "beta", "alpha"
	Deprecated bool     // Whether this version is deprecated
	SpecType   string   // Full type name for the spec (e.g., "user.UserSpec")
	StatusType string   // Full type name for the status (e.g., "user.UserStatus")
	TypeName   string   // Full type name (e.g., "*user.User")
	Package    string   // Import path for this version
	Transforms []string // List of transformations applied in this version
}

// SpecField represents a field in the resource spec
type SpecField struct {
	Name         string // Field name (e.g., "Description")
	JSONName     string // JSON tag name (e.g., "description")
	Type         string // Go type (e.g., "string", "int")
	EntType      string // Ent storage type selected for dedicated schemas
	EntName      string // Ent field (column) name for dedicated schemas
	Required     bool   // Whether field is required
	ExampleValue string // Example value for documentation
}

// ResourceMetadata holds metadata about a resource type for code generation
type ResourceMetadata struct {
	Name         string            // e.g., "User"
	PluralName   string            // e.g., "users"
	Package      string            // e.g., "github.com/example/app/pkg/resources/user"
	PackageAlias string            // e.g., "user"
	TypeName     string            // e.g., "*user.User"
	SpecType     string            // e.g., "user.UserSpec"
	StatusType   string            // e.g., "user.UserStatus"
	URLPath      string            // e.g., "/users"
	StorageName  string            // e.g., "User" for storage function names
	Tags         map[string]string // Additional metadata
	SpecFields   []SpecField       // Fields in the Spec struct

	RevisioningEnabled bool
	BareNameSelector   string

	// Multi-version support
	Versions        []SchemaVersion // Multiple schema versions
	DefaultVersion  string          // Default schema version
	APIGroupVersion string          // API group version (e.g., "v2")

	// Annotations support (Phase 2: Issue #62)
	Annotations *annotations.ResourceAnnotations // Fabrica annotations from +fabrica: comments
}

// GeneratorConfig holds configuration values for code generation
// These values are passed to templates and affect what code is generated
type GeneratorConfig struct {
	Features FeatureConfig

	OpenAPIServerURL         string
	OpenAPIServerDescription string

	// Validation configuration
	ValidationEnabled bool
	ValidationMode    string // strict, warn, disabled

	// Conditional requests configuration
	ConditionalEnabled bool
	ETagAlgorithm      string // sha256, md5

	// Versioning configuration
	VersioningEnabled bool
	VersionStrategy   string // header, url, both

	// Events configuration
	EventsEnabled bool
	EventBusType  string // memory, nats, kafka

	// Metrics configuration
	MetricsEnabled bool

	// Storage configuration
	StorageType string // file, ent, custom
	DBDriver    string // postgres, mysql, sqlite

	// TokenSmith-first Security generation toggles.
	//
	// NOTE: WithAuth is the legacy template toggle for generating auth-related
	// scaffolding (go.mod + init/main stubs). We map Security.AuthN onto it.
	WithAuth bool

	SecurityAuthNEnabled bool
}

// Generator handles code generation for resources
type Generator struct {
	OutputDir   string
	PackageName string
	ModulePath  string
	Resources   []ResourceMetadata
	Templates   map[string]*template.Template
	StorageType string           // "file", "ent", or "custom" - type of storage backend to generate
	DBDriver    string           // "postgres", "mysql", "sqlite" - database driver for Ent
	Verbose     bool             // Enable verbose output showing files being generated
	Config      *GeneratorConfig // Configuration for generation
	Version     string           // Fabrica version used for generation
	Commit      string           // Fabrica git commit SHA used for generation

	// Emitters overrides code emission for this Generator only. Use
	// SetEmitter to populate it; see emitter.go for the extension point.
	Emitters map[EmitterKind]ResourceEmitter

	// Instance-local fault injection for transaction filesystem operations.
	featureTransactionHook  func(operation, path string) error
	featureTransactionWrite func(*os.File, []byte) (int, error)
}

// NewGenerator creates a new code generator
func NewGenerator(outputDir, packageName, modulePath string) *Generator {
	return &Generator{
		OutputDir:   outputDir,
		PackageName: packageName,
		ModulePath:  modulePath,
		Resources:   make([]ResourceMetadata, 0),
		Templates:   make(map[string]*template.Template),
		StorageType: "file", // Default to file storage
		DBDriver:    "sqlite",
		Config: &GeneratorConfig{
			OpenAPIServerURL:     DefaultOpenAPIServerURL,
			ValidationEnabled:    true,
			ValidationMode:       "strict",
			ConditionalEnabled:   true,
			ETagAlgorithm:        "sha256",
			VersioningEnabled:    false,
			VersionStrategy:      "header",
			EventsEnabled:        false,
			EventBusType:         "memory",
			StorageType:          "file",
			DBDriver:             "sqlite",
			WithAuth:             false,
			SecurityAuthNEnabled: false,
		},
	}
}

// SetStorageType sets the storage backend type ("file", "ent", or "custom")
func (g *Generator) SetStorageType(storageType string) {
	g.StorageType = storageType
}

// SetDBDriver sets the database driver for Ent ("postgres", "mysql", "sqlite")
func (g *Generator) SetDBDriver(driver string) {
	g.DBDriver = driver
}

// SetAuthEnabled maps auth enablement onto all auth-related generator toggles.
// This provides a stable API for callers and avoids direct mutation of config internals.
func (g *Generator) SetAuthEnabled(enabled bool) {
	g.Config.WithAuth = enabled
	g.Config.SecurityAuthNEnabled = enabled
}

func (g *Generator) commonTemplateData(templateName string) map[string]interface{} {
	now := time.Now().UTC()

	return map[string]interface{}{
		"Version":       g.Version,
		"FabricaCommit": g.Commit,
		"GeneratedAt":   now.Format(time.RFC3339),
		"CopyrightYear": now.Year(),
		"Template":      templateName,
	}
}

var generatedTimestampLineRE = regexp.MustCompile(`(?m)^((?://|#)\sGenerated(?: at)?:\s|Generated(?: at)?:\s).*$`)
var generatedVersionLineRE = regexp.MustCompile(`(?mi)^// Code generated by fabrica(?: .*)?\. DO NOT EDIT\.$`)

func generatedFileIdentity(version, commit string) []byte {
	identityCommit := strings.TrimSpace(commit)
	if identityCommit == "" || identityCommit == "none" {
		return nil
	}

	identityVersion := strings.TrimSpace(version)
	if identityVersion == "" {
		identityVersion = "dev"
	}

	identity := fmt.Sprintf("%s (commit: %s)", identityVersion, identityCommit)
	return []byte(fmt.Sprintf("// Code generated by Fabrica %s. DO NOT EDIT.", identity))
}

func applyGeneratedFileIdentity(content, identityLine []byte) []byte {
	if len(identityLine) == 0 {
		return content
	}

	if generatedVersionLineRE.Match(content) {
		return generatedVersionLineRE.ReplaceAll(content, identityLine)
	}

	return content
}

func normalizeGeneratedTimestamps(content []byte) []byte {
	normalized := generatedTimestampLineRE.ReplaceAll(content, []byte("${1}<normalized>"))
	return generatedVersionLineRE.ReplaceAll(normalized, []byte("// Code generated by Fabrica <normalized>. DO NOT EDIT."))
}

func writeGeneratedFile(path string, content []byte) (bool, error) {
	existing, err := os.ReadFile(path)
	if err == nil {
		if bytes.Equal(existing, content) {
			return false, nil
		}

		if bytes.Equal(normalizeGeneratedTimestamps(existing), normalizeGeneratedTimestamps(content)) {
			return false, nil
		}
	} else if !os.IsNotExist(err) {
		return false, err
	}

	if err := os.WriteFile(path, content, 0644); err != nil {
		return false, err
	}

	return true, nil
}

func (g *Generator) writeGeneratedFile(path string, content []byte) (bool, error) {
	identityLine := generatedFileIdentity(g.Version, g.Commit)
	return writeGeneratedFile(path, applyGeneratedFileIdentity(content, identityLine))
}

func (g *Generator) mergeCommonTemplateData(templateName string, data map[string]interface{}) map[string]interface{} {
	if data == nil {
		data = make(map[string]interface{})
	}

	for key, value := range g.commonTemplateData(templateName) {
		if _, exists := data[key]; !exists {
			data[key] = value
		}
	}

	return data
}

// templateData creates a standardized data structure for template execution
// This ensures all templates have access to version, timestamp, and template name
func (g *Generator) templateData(resource ResourceMetadata, templateName string) map[string]interface{} {
	// Determine per-resource versioning flag from tags
	perResVersioning := false
	if resource.Tags != nil {
		if v, ok := resource.Tags["versioning"]; ok && (v == "enabled" || v == "true" || v == "1") {
			perResVersioning = true
		}
	}

	// Determine if this is a versioned project (uses apis/ directory structure)
	// vs legacy mode (uses pkg/resources/ with embedded resource.Resource)
	isVersioned := g.Config.VersioningEnabled && strings.Contains(resource.Package, "/apis/")

	// Build unique imports for this resource + all resources
	imports := make(map[string]string) // path -> alias
	for _, r := range g.Resources {
		imports[r.Package] = r.PackageAlias
	}
	type Import struct {
		Path  string
		Alias string
	}
	var uniqueImports []Import
	for path, alias := range imports {
		uniqueImports = append(uniqueImports, Import{Path: path, Alias: alias})
	}

	return g.mergeCommonTemplateData(templateName, map[string]interface{}{
		"Name":                    resource.Name,
		"PluralName":              resource.PluralName,
		"Package":                 resource.Package,
		"PackageAlias":            resource.PackageAlias,
		"TypeName":                resource.TypeName,
		"SpecType":                resource.SpecType,
		"StatusType":              resource.StatusType,
		"URLPath":                 resource.URLPath,
		"StorageName":             resource.StorageName,
		"StorageType":             g.StorageType,
		"Tags":                    resource.Tags,
		"RevisioningEnabled":      resource.RevisioningEnabled,
		"BareNameSelector":        resource.BareNameSelector,
		"PerResourceVersioning":   perResVersioning,
		"IsVersioned":             isVersioned,
		"ConditionalEnabled":      g.Config.ConditionalEnabled,
		"ValidationMode":          g.Config.ValidationMode,
		"SpecFields":              normalizeSpecFields(resource.SpecFields),
		"Versions":                resource.Versions,
		"DefaultVersion":          resource.DefaultVersion,
		"APIGroupVersion":         resource.APIGroupVersion,
		"UniqueImports":           uniqueImports,
		"ModulePath":              g.ModulePath,
		"Annotations":             resource.Annotations,
		"EntSchema":               entSchemaMetadata(resource),
		"EntAdapter":              entAdapterMetadata(resource),
		"ReconcileRequeueMinutes": g.featureSelection().Normalize().ReconcileRequeueMinutes,
	})
}

type entSchemaData struct {
	HasHashedFields    bool
	HasBcryptFields    bool
	HasSHA256Fields    bool
	HasNonBTreeIndexes bool
}

type entAdapterData struct {
	HasDurationFields bool
}

func entAdapterMetadata(resource ResourceMetadata) entAdapterData {
	var data entAdapterData
	for _, field := range normalizeSpecFields(resource.SpecFields) {
		if field.EntType == "duration" {
			data.HasDurationFields = true
		}
	}
	return data
}

func normalizeSpecFields(fields []SpecField) []SpecField {
	normalized := make([]SpecField, len(fields))
	for i, field := range fields {
		normalized[i] = field
		if normalized[i].EntType == "" {
			normalized[i].EntType = entTypeForTypeString(field.Type)
		}
		normalized[i].EntName = entColumnName(field)
	}
	return normalized
}

// dedicatedMetadataColumns are the Ent fields every dedicated schema defines
// ahead of its Spec columns.
var dedicatedMetadataColumns = []string{
	"envelope", "uid", "name", "namespace", "api_version", "kind",
	"created_at", "updated_at", "resource_version",
}

// reservedEntColumnPrefix renames Spec columns that would otherwise collide
// with a dedicated metadata column or Ent's implicit "id".
const reservedEntColumnPrefix = "spec_"

// entColumnName returns the Ent field (column) name for a dedicated Spec
// field. It is the JSON name unless that collides, case-insensitively or by
// Ent Go identifier, with a metadata column or Ent's implicit ID; such names
// get reservedEntColumnPrefix. API JSON keeps the original name.
func entColumnName(field SpecField) string {
	if field.EntName != "" {
		return field.EntName
	}
	name := field.JSONName
	if name == "" {
		name = field.Name
	}
	goName := entGoName(name)
	for _, column := range append([]string{"id"}, dedicatedMetadataColumns...) {
		if strings.EqualFold(name, column) || goName == entGoName(column) {
			return reservedEntColumnPrefix + name
		}
	}
	return name
}

// entAcronyms mirrors the initialisms Ent registers in its default ruleset
// (entc/gen/func.go ruleset()). Ent uppercases a word only when its all-caps
// form is one of these; otherwise it merely capitalizes the first rune.
var entAcronyms = map[string]struct{}{
	"ACL": {}, "API": {}, "ASCII": {}, "AWS": {}, "CPU": {}, "CSS": {}, "DNS": {},
	"EOF": {}, "GB": {}, "GUID": {}, "HCL": {}, "HTML": {}, "HTTP": {}, "HTTPS": {},
	"ID": {}, "IP": {}, "JSON": {}, "KB": {}, "LHS": {}, "MAC": {}, "MB": {},
	"QPS": {}, "RAM": {}, "RHS": {}, "RPC": {}, "SLA": {}, "SMTP": {}, "SQL": {},
	"SSH": {}, "SSO": {}, "TCP": {}, "TLS": {}, "TTL": {}, "UDP": {}, "UI": {},
	"UID": {}, "URI": {}, "URL": {}, "UTF8": {}, "UUID": {}, "VM": {}, "XML": {},
	"XMPP": {}, "XSRF": {}, "XSS": {},
}

// entGoName replicates Ent's pascal() applied to a schema field name (the
// column, see entColumnName). Ent derives its Go
// method and accessor names from the column, e.g. column "apiKey" yields
// method "SetApiKey" and field "ApiKey" (Ent does NOT apply Go initialisms
// unless the whole word is a registered acronym). This must match Ent exactly
// so generated adapters reference the correct Ent identifiers.
func entGoName(column string) string {
	if column == "" {
		return ""
	}
	words := strings.FieldsFunc(column, func(r rune) bool {
		return r == '_' || r == '-' || r == ' '
	})
	for i, w := range words {
		if w == "" {
			continue
		}
		if _, ok := entAcronyms[strings.ToUpper(w)]; ok {
			words[i] = strings.ToUpper(w)
		} else {
			words[i] = strings.ToUpper(w[:1]) + w[1:]
		}
	}
	return strings.Join(words, "")
}

// entFieldName returns the Ent-generated Go accessor/method base name for a
// field (e.g. "ApiKey" for column "apiKey", "SpecID" for JSON name "ID"),
// used by storage adapters.
func entFieldName(field SpecField) string {
	return entGoName(entColumnName(field))
}

// entNillable reports whether a field is a Go pointer stored in an Optional,
// Nillable Ent column, so nil round-trips as NULL rather than a zero value.
func entNillable(field SpecField) bool {
	return field.EntType == "time_ptr" || field.EntType == "bool_ptr"
}

func entSetter(field SpecField) string {
	if entNillable(field) {
		return "SetNillable" + entFieldName(field)
	}
	return "Set" + entFieldName(field)
}

func isDedicatedResource(resource ResourceMetadata) bool {
	return resource.Annotations != nil && resource.Annotations.StorageMode == annotations.StorageModeDedicated
}

func hasHashedStorage(r ResourceMetadata) bool {
	if !isDedicatedResource(r) {
		return false
	}
	for _, field := range r.Annotations.Fields {
		if field != nil && field.Storage != nil && field.Storage.Type == annotations.StorageTypeHashed {
			return true
		}
	}
	return false
}

func entSetExpr(field SpecField, expr string) string {
	switch field.EntType {
	case "duration":
		return "int64(" + expr + ")"
	case "string", "int", "bool", "int64", "float64":
		valueType := entValueType(field)
		if field.Type != valueType {
			return valueType + "(" + expr + ")"
		}
		return expr
	default:
		return expr
	}
}

func resourceSetExpr(field SpecField, expr string) string {
	switch field.EntType {
	case "duration":
		return field.Type + "(" + expr + ")"
	case "string", "int", "bool", "int64", "float64":
		if field.Type != entValueType(field) {
			return field.Type + "(" + expr + ")"
		}
		return expr
	default:
		return expr
	}
}

func entValueType(field SpecField) string {
	switch field.EntType {
	case "string":
		return "string"
	case "int":
		return "int"
	case "bool":
		return "bool"
	case "int64", "duration":
		return "int64"
	case "float64":
		return "float64"
	default:
		return ""
	}
}

func optionalSpecCondition(field SpecField, expr string) string {
	switch field.EntType {
	case "string":
		return expr + ` != ""`
	case "int", "int64", "float64", "duration":
		return expr + " != 0"
	case "bool":
		return expr
	case "time":
		return "!" + expr + ".IsZero()"
	case "time_ptr", "bool_ptr", "strings", "bytes", "time_slice", "string_map":
		return expr + " != nil"
	default:
		return "false"
	}
}

func hasOptionalSpecCondition(field SpecField) bool {
	return optionalSpecCondition(field, "") != "false"
}

func entSchemaMetadata(resource ResourceMetadata) entSchemaData {
	var data entSchemaData
	if resource.Annotations == nil {
		return data
	}

	for _, field := range normalizeSpecFields(resource.SpecFields) {
		annots := resource.Annotations.Fields[field.Name]
		if annots == nil {
			continue
		}
		if annots.Storage != nil && annots.Storage.Type == annotations.StorageTypeHashed {
			data.HasHashedFields = true
			switch annots.Storage.Hash.Algorithm {
			case annotations.HashAlgorithmBcrypt:
				data.HasBcryptFields = true
			case annotations.HashAlgorithmSHA256:
				data.HasSHA256Fields = true
			}
		}
		if annots.Index != nil && annots.Index.Type != annotations.IndexTypeBTree {
			data.HasNonBTreeIndexes = true
		}
	}

	for _, idx := range resource.Annotations.Indexes {
		if idx != nil && idx.Type != annotations.IndexTypeBTree {
			data.HasNonBTreeIndexes = true
		}
	}

	return data
}

// globalTemplateData creates template data for templates that process all resources at once
// (e.g., models, routes, registration files)
func (g *Generator) globalTemplateData(templateName string) map[string]interface{} {
	// Deduplicate imports
	imports := make(map[string]string) // path -> alias
	for _, r := range g.Resources {
		imports[r.Package] = r.PackageAlias
	}

	type Import struct {
		Path  string
		Alias string
	}
	var uniqueImports []Import
	for path, alias := range imports {
		uniqueImports = append(uniqueImports, Import{Path: path, Alias: alias})
	}

	return g.mergeCommonTemplateData(templateName, map[string]interface{}{
		"PackageName":          g.PackageName,
		"ModulePath":           g.ModulePath,
		"TokenSmithModulePath": constants.TokenSmithModulePath,
		"Resources":            g.Resources,
		"UniqueImports":        uniqueImports,
		"ProjectName":          g.extractProjectName(),
		"ServiceName":          g.extractServiceName(),
		"StorageType":          g.StorageType,
		"DBDriver":             g.DBDriver,
		"Config":               g.Config,
		"WithAuth":             g.Config.WithAuth,
	})
}

// middlewareData creates template data for middleware templates
func (g *Generator) middlewareData(templateName string) map[string]interface{} {
	return g.mergeCommonTemplateData(templateName, map[string]interface{}{
		"ValidationMode":    g.Config.ValidationMode,
		"ValidationEnabled": g.Config.ValidationEnabled,
		"ETagAlgorithm":     g.Config.ETagAlgorithm,
		"VersionStrategy":   g.Config.VersionStrategy,
		"EventBusType":      g.Config.EventBusType,
		"EventsEnabled":     g.Config.EventsEnabled,
	})
}

// ParseResourceAnnotations parses Fabrica annotations from a Go source file
//
// This function scans a Go source file for resource type definitions and extracts
// Fabrica annotations (+fabrica: directives) from comments. For Fabrica resources,
// this parses both the resource type (for +fabrica:resource, +fabrica:storage) and
// the Spec type (for field-level annotations).
//
// Parameters:
//   - filePath: Path to the Go source file containing resource definitions
//   - resourceName: Name of the resource type to parse annotations for
//
// Returns:
//   - *annotations.ResourceAnnotations: Parsed annotations, or nil if not found
//   - error: Parse or validation error
//
// Example:
//
//	annots, err := g.ParseResourceAnnotations("apis/v1/token_types.go", "Token")
//	if err != nil {
//	    return err
//	}
func (g *Generator) ParseResourceAnnotations(filePath, resourceName string) (*annotations.ResourceAnnotations, error) {
	// The two-declaration merge (<Name> for type-level, <Name>Spec for
	// field-level) lives in pkg/annotations so this path and the package's own
	// public API cannot drift apart.
	resourceAnnotations, err := annotations.ParseResourceFile(filePath, resourceName)
	if err != nil {
		return nil, err
	}

	if err := annotations.Validate(resourceAnnotations); err != nil {
		return nil, fmt.Errorf("validate annotations for %s: %w", resourceName, err)
	}

	if g.DBDriver != "" {
		if err := annotations.ValidateForDatabase(resourceAnnotations, g.DBDriver); err != nil {
			return nil, fmt.Errorf("annotations incompatible with %s: %w", g.DBDriver, err)
		}
	}

	return resourceAnnotations, nil
}

// RegisterResource adds a resource type for code generation
func (g *Generator) RegisterResource(resourceType interface{}) error {
	t := reflect.TypeOf(resourceType)
	if t.Kind() == reflect.Pointer {
		t = t.Elem()
	}

	// Extract resource metadata
	name := t.Name()
	pluralName := strings.ToLower(name) + "s"

	// Determine spec type name
	specTypeName := name + "Spec"

	// Determine storage function name
	storageName := name

	// Extract package path and create correct import paths
	pkgPath := t.PkgPath()
	var packageImport, typePrefix string

	// Get the last part of the package path
	parts := strings.Split(pkgPath, "/")
	if len(parts) > 0 {
		typePrefix = parts[len(parts)-1]
		packageImport = pkgPath
	} else {
		typePrefix = "resources"
		packageImport = pkgPath
	}

	// Extract spec fields using reflection
	specFields := extractSpecFields(t)

	// Initialize default version metadata
	defaultVersion := SchemaVersion{
		Version:    "v1",
		IsDefault:  true,
		Stability:  "stable",
		Deprecated: false,
		SpecType:   fmt.Sprintf("%s.%s", typePrefix, specTypeName),
		StatusType: fmt.Sprintf("%s.%sStatus", typePrefix, name),
		TypeName:   fmt.Sprintf("*%s.%s", typePrefix, name),
		Package:    packageImport,
		Transforms: []string{},
	}

	metadata := ResourceMetadata{
		Name:            name,
		PluralName:      pluralName,
		Package:         packageImport,
		PackageAlias:    typePrefix,
		TypeName:        fmt.Sprintf("*%s.%s", typePrefix, name),
		SpecType:        fmt.Sprintf("%s.%s", typePrefix, specTypeName),
		StatusType:      fmt.Sprintf("%s.%sStatus", typePrefix, name),
		URLPath:         fmt.Sprintf("/%s", pluralName),
		StorageName:     storageName,
		Tags:            make(map[string]string),
		SpecFields:      specFields,
		Versions:        []SchemaVersion{defaultVersion},
		DefaultVersion:  "v1",
		APIGroupVersion: "v1", // Default API group version
	}

	g.Resources = append(g.Resources, metadata)
	return nil
}

// SetResourceTag sets a tag key/value on a registered resource by name.
// If the resource isn't found, this is a no-op.
func (g *Generator) SetResourceTag(resourceName, key, value string) {
	for i := range g.Resources {
		if g.Resources[i].Name == resourceName {
			if g.Resources[i].Tags == nil {
				g.Resources[i].Tags = make(map[string]string)
			}
			g.Resources[i].Tags[key] = value
			return
		}
	}
}

// SetResourceRevisioning enables immutable revision model generation for a resource.
func (g *Generator) SetResourceRevisioning(resourceName, bareNameSelector string) error {
	for i := range g.Resources {
		if g.Resources[i].Name == resourceName {
			g.Resources[i].RevisioningEnabled = true
			g.Resources[i].BareNameSelector = bareNameSelector
			return nil
		}
	}
	return fmt.Errorf("resource %s is not registered", resourceName)
}

// SetResourcePath overrides the generated HTTP path for a registered resource.
func (g *Generator) SetResourcePath(resourceName, resourcePath string) error {
	if err := resourcepath.Validate(resourcePath); err != nil {
		return err
	}
	for i := range g.Resources {
		if g.Resources[i].Name == resourceName {
			for j := range g.Resources {
				if j != i && g.Resources[j].URLPath == resourcePath {
					return fmt.Errorf("resource path %s for %s collides with %s", resourcePath, resourceName, g.Resources[j].Name)
				}
			}
			g.Resources[i].URLPath = resourcePath
			return nil
		}
	}
	return fmt.Errorf("resource %s is not registered", resourceName)
}

// SetResourceAnnotations sets Fabrica annotations on a registered resource
//
// This allows setting annotations after a resource has been registered via RegisterResource.
// Useful when annotation parsing happens separately from resource registration.
//
// Parameters:
//   - resourceName: Name of the resource to set annotations on
//   - annots: Parsed annotations to attach to the resource
//
// Example:
//
//	g.RegisterResource(&v1.Token{})
//	annots, _ := g.ParseResourceAnnotations("apis/v1/token_types.go", "Token")
//	g.SetResourceAnnotations("Token", annots)
func (g *Generator) SetResourceAnnotations(resourceName string, annots *annotations.ResourceAnnotations) {
	for i := range g.Resources {
		if g.Resources[i].Name == resourceName {
			g.Resources[i].Annotations = annots
			return
		}
	}
}

// extractSpecFields uses reflection to extract field information from a Spec struct
func extractSpecFields(resourceType reflect.Type) []SpecField {
	var fields []SpecField

	// Find the Spec field in the resource
	for i := 0; i < resourceType.NumField(); i++ {
		field := resourceType.Field(i)
		if field.Name == "Spec" {
			specType := field.Type
			if specType.Kind() == reflect.Pointer {
				specType = specType.Elem()
			}

			// Iterate through spec fields
			for j := 0; j < specType.NumField(); j++ {
				specField := specType.Field(j)

				// Skip unexported fields
				if !specField.IsExported() {
					continue
				}

				// Extract JSON tag
				jsonTag := specField.Tag.Get("json")
				jsonName := specField.Name
				if jsonTag != "" {
					// Parse json tag (format: "name,omitempty" or just "name")
					parts := strings.Split(jsonTag, ",")
					if parts[0] != "" && parts[0] != "-" {
						jsonName = parts[0]
					}
				}

				// Check if required from validate tag
				validateTag := specField.Tag.Get("validate")
				required := strings.Contains(validateTag, "required")

				// Generate example value based on type
				exampleValue := generateExampleValue(specField.Type, specField.Name)

				fields = append(fields, SpecField{
					Name:         specField.Name,
					JSONName:     jsonName,
					Type:         specField.Type.String(),
					EntType:      entTypeForReflect(specField.Type),
					Required:     required,
					ExampleValue: exampleValue,
				})
			}
			break
		}
	}

	return fields
}

func entTypeForReflect(t reflect.Type) string {
	if t == reflect.TypeOf(time.Duration(0)) {
		return "duration"
	}
	if t == reflect.TypeOf(time.Time{}) {
		return "time"
	}
	if t.Kind() == reflect.Pointer && t.Elem() == reflect.TypeOf(time.Time{}) {
		return "time_ptr"
	}
	if t.Kind() == reflect.Pointer && t.Elem() == reflect.TypeOf(false) {
		return "bool_ptr"
	}
	if isJSONColumnType(t) {
		return "json"
	}
	if t.Kind() == reflect.Slice {
		switch {
		case t.Elem() == reflect.TypeOf(byte(0)):
			return "bytes"
		case t.Elem().Kind() == reflect.String && t.Elem().PkgPath() == "":
			return "strings"
		case t.Elem() == reflect.TypeOf(time.Time{}):
			return "time_slice"
		default:
			return ""
		}
	}
	if t.Kind() == reflect.Map && t.Key().Kind() == reflect.String && t.Key().PkgPath() == "" && t.Elem().Kind() == reflect.String && t.Elem().PkgPath() == "" {
		return "string_map"
	}
	switch t.Kind() {
	case reflect.String:
		return "string"
	case reflect.Int:
		return "int"
	case reflect.Bool:
		return "bool"
	case reflect.Int64:
		return "int64"
	case reflect.Float64:
		return "float64"
	default:
		return ""
	}
}

// isJSONColumnType reports whether a dedicated Spec field is stored as a JSON
// column: a struct (including an embedded one), a pointer to a struct, a slice
// of structs or struct pointers, or an empty interface. time.Time has its own
// column types and is excluded.
func isJSONColumnType(t reflect.Type) bool {
	isStruct := func(t reflect.Type) bool {
		return t.Kind() == reflect.Struct && t != reflect.TypeOf(time.Time{})
	}
	switch t.Kind() {
	case reflect.Interface:
		return t.NumMethod() == 0
	case reflect.Struct:
		return isStruct(t)
	case reflect.Pointer:
		return isStruct(t.Elem())
	case reflect.Slice:
		elem := t.Elem()
		if elem.Kind() == reflect.Pointer {
			elem = elem.Elem()
		}
		return isStruct(elem)
	default:
		return false
	}
}

func entTypeForTypeString(typeName string) string {
	switch typeName {
	case "string":
		return "string"
	case "int":
		return "int"
	case "bool":
		return "bool"
	case "int64":
		return "int64"
	case "float64":
		return "float64"
	case "time.Duration":
		return "duration"
	case "time.Time":
		return "time"
	case "*time.Time":
		return "time_ptr"
	case "*bool":
		return "bool_ptr"
	case "[]string":
		return "strings"
	case "[]byte", "[]uint8":
		return "bytes"
	case "[]time.Time":
		return "time_slice"
	case "map[string]string":
		return "string_map"
	default:
		return ""
	}
}

// generateExampleValue creates an example value based on the field type and name
func generateExampleValue(t reflect.Type, fieldName string) string {
	// Handle common types
	switch t.Kind() {
	case reflect.String:
		// Try to generate contextual examples based on field name
		lowerName := strings.ToLower(fieldName)
		switch {
		case strings.Contains(lowerName, "name"):
			return "example-name"
		case strings.Contains(lowerName, "description"):
			return "Example description"
		case strings.Contains(lowerName, "email"):
			return "user@example.com"
		case strings.Contains(lowerName, "url"), strings.Contains(lowerName, "uri"):
			return "https://example.com"
		case strings.Contains(lowerName, "ip"), strings.Contains(lowerName, "address"):
			return "192.168.1.1"
		case strings.Contains(lowerName, "location"):
			return "DataCenter A"
		default:
			return "example-value"
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return "42"
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return "42"
	case reflect.Float32, reflect.Float64:
		return "3.14"
	case reflect.Bool:
		return "true"
	case reflect.Slice:
		elemType := t.Elem()
		if elemType.Kind() == reflect.String {
			return `["item1","item2"]`
		}
		return "[]"
	case reflect.Map:
		return `{"key":"value"}`
	default:
		return `{}`
	}
}

// AddResourceVersion adds a new schema version to an existing resource
func (g *Generator) AddResourceVersion(resourceName string, version SchemaVersion) error {
	for i, resource := range g.Resources {
		if resource.Name == resourceName {
			// Check if version already exists
			for _, existingVersion := range resource.Versions {
				if existingVersion.Version == version.Version {
					return fmt.Errorf("version %s already exists for resource %s", version.Version, resourceName)
				}
			}

			// Add the new version
			g.Resources[i].Versions = append(g.Resources[i].Versions, version)

			// Update default if this version is marked as default
			if version.IsDefault {
				g.Resources[i].DefaultVersion = version.Version
			}

			return nil
		}
	}
	return fmt.Errorf("resource %s not found", resourceName)
}

// SetAPIGroupVersion sets the API group version for all resources
func (g *Generator) SetAPIGroupVersion(apiGroupVersion string) {
	for i := range g.Resources {
		g.Resources[i].APIGroupVersion = apiGroupVersion
	}
}

// GetResourceByName returns the metadata for a specific resource
func (g *Generator) GetResourceByName(name string) (*ResourceMetadata, bool) {
	for i, resource := range g.Resources {
		if resource.Name == name {
			return &g.Resources[i], true
		}
	}
	return nil, false
}

// GenerateAll generates all code artifacts
func (g *Generator) GenerateAll() error {
	if g.PackageName == "main" {
		if err := g.ValidateTypeIDPrefixes(); err != nil {
			return err
		}
	}
	if err := g.LoadTemplates(); err != nil {
		return err
	}
	// Generate based on package type
	switch g.PackageName {
	case "main":
		if _, err := validation.ResolveMode(g.Config.ValidationEnabled, g.Config.ValidationMode); err != nil {
			return err
		}
		// Server code - handlers, routes, models, storage, and openapi
		if err := g.PrepareFeatureGeneration(true); err != nil {
			return err
		}

		// Generate Ent schemas first if using Ent storage
		if g.StorageType == "ent" {
			if err := g.GenerateEntSchemas(); err != nil {
				return err
			}
			if err := g.GenerateEntAdapter(); err != nil {
				return err
			}
			if err := g.GenerateEntHelpers(); err != nil {
				return err
			}
		}

		if err := g.GenerateModels(); err != nil {
			return err
		}
		// Generate API versions (hub/spoke) if apis.yaml exists
		if err := g.GenerateAPIVersions(); err != nil {
			return err
		}
		if err := g.GenerateHandlers(); err != nil {
			return err
		}
		if err := g.GenerateFeatures(); err != nil {
			return err
		}
		if err := g.GenerateRoutes(); err != nil {
			return err
		}
		if err := g.GenerateAuthZClassifier(); err != nil {
			return err
		}
		if err := g.GenerateAuthZStarterFiles(); err != nil {
			return err
		}
		// Export/import commands only work with Ent storage (they use Ent-specific query methods)
		if g.StorageType == "ent" {
			if err := g.GenerateExportCommand(); err != nil {
				return err
			}
			if err := g.GenerateImportCommand(); err != nil {
				return err
			}
		}
		if err := g.GenerateStorage(); err != nil {
			return err
		}
		if err := g.GenerateOpenAPI(); err != nil {
			return err
		}
		if err := g.GenerateServerVersion(); err != nil {
			return err
		}
	case "client":
		// Client code - client and models only
		if err := g.GenerateClient(); err != nil {
			return err
		}
		if err := g.GenerateClientModels(); err != nil {
			return err
		}
		if err := g.GenerateClientVersion(); err != nil {
			return err
		}
	case "reconcile":
		// Reconciliation code - reconcilers, registration, and event handlers
		if err := g.GenerateReconcilers(); err != nil {
			return err
		}
		if err := g.GenerateReconcilerRegistration(); err != nil {
			return err
		}
		if err := g.GenerateEventHandlers(); err != nil {
			return err
		}
	default:
		return fmt.Errorf("unsupported package type: %s", g.PackageName)
	}

	return nil
}

// GenerateStorage generates storage operations for server
func (g *Generator) GenerateStorage() error {
	if g.StorageType == "custom" {
		fmt.Printf("📁 Skipping storage layer generation (custom storage)\n")
		return nil
	}

	fmt.Printf("📁 Generating storage layer (%s)...\n", g.StorageType)
	var buf bytes.Buffer

	// Use appropriate template based on storage type
	templateName := "storage"
	templatePath := "storage/file.go.tmpl"
	if g.StorageType == "ent" {
		templateName = "storageEnt"
		templatePath = "storage/ent.go.tmpl"
	}

	data := g.globalTemplateData(templatePath)

	if err := g.Templates[templateName].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute storage template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated storage code: %w", err)
	}

	// Write storage to internal/storage directory instead of output directory
	storageDir := filepath.Join("internal", "storage")
	if err := os.MkdirAll(storageDir, 0755); err != nil {
		return fmt.Errorf("failed to create storage directory: %w", err)
	}

	filename := filepath.Join(storageDir, "storage_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write storage file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateClientModels generates models specifically for client package
func (g *Generator) GenerateClientModels() error {
	fmt.Printf("📊 Generating client models...\n")
	var buf bytes.Buffer
	data := g.globalTemplateData("client/models.go.tmpl")

	if err := g.Templates["clientModels"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute client models template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated client models code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "models_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write client models file: %w", err)
	}

	// Always show client generation output (not just in verbose mode)
	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateReconcilers generates reconciler code for all resources
func (g *Generator) GenerateReconcilers() error {
	for _, resource := range g.Resources {
		// Generate the boilerplate file (always regenerated)
		var buf bytes.Buffer
		data := g.templateData(resource, "reconciliation/reconciler.go.tmpl")

		if err := g.Templates["reconciler"].Execute(&buf, data); err != nil {
			return fmt.Errorf("failed to execute reconciler template for %s: %w", resource.Name, err)
		}

		formatted, err := format.Source(buf.Bytes())
		if err != nil {
			return fmt.Errorf("failed to format generated reconciler code for %s: %w", resource.Name, err)
		}

		filename := filepath.Join(g.OutputDir, fmt.Sprintf("%s_reconciler_generated.go", strings.ToLower(resource.Name)))
		if _, err := g.writeGeneratedFile(filename, formatted); err != nil {
			return fmt.Errorf("failed to write reconciler file for %s: %w", resource.Name, err)
		}

		// Generate the user-editable stub file (only if it doesn't exist)
		stubFilename := filepath.Join(g.OutputDir, fmt.Sprintf("%s_reconciler.go", strings.ToLower(resource.Name)))
		if _, err := os.Stat(stubFilename); os.IsNotExist(err) {
			var stubBuf bytes.Buffer
			stubData := g.templateData(resource, "reconciliation/stub.go.tmpl")
			if err := g.Templates["reconcilerStub"].Execute(&stubBuf, stubData); err != nil {
				return fmt.Errorf("failed to execute reconciler stub template for %s: %w", resource.Name, err)
			}

			stubFormatted, err := format.Source(stubBuf.Bytes())
			if err != nil {
				return fmt.Errorf("failed to format generated reconciler stub code for %s: %w", resource.Name, err)
			}

			if _, err := g.writeGeneratedFile(stubFilename, stubFormatted); err != nil {
				return fmt.Errorf("failed to write reconciler stub file for %s: %w", resource.Name, err)
			}
		}
	}

	return nil
}

// GenerateReconcilerRegistration generates the reconciler registration code
func (g *Generator) GenerateReconcilerRegistration() error {
	var buf bytes.Buffer
	data := g.globalTemplateData("reconciliation/registration.go.tmpl")

	if err := g.Templates["reconcilerRegistration"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute reconciler registration template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated reconciler registration code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "registration_generated.go")
	if _, err := g.writeGeneratedFile(filename, formatted); err != nil {
		return fmt.Errorf("failed to write reconciler registration file: %w", err)
	}

	return nil
}

// GenerateEventHandlers generates cross-resource event handler code
func (g *Generator) GenerateEventHandlers() error {
	var buf bytes.Buffer
	data := g.globalTemplateData("reconciliation/event-handlers.go.tmpl")

	if err := g.Templates["eventHandlers"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute event handlers template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated event handlers code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "event_handlers_generated.go")
	if _, err := g.writeGeneratedFile(filename, formatted); err != nil {
		return fmt.Errorf("failed to write event handlers file: %w", err)
	}

	return nil
}

// LoadTemplates loads code generation templates from embedded filesystem
func (g *Generator) LoadTemplates() error {
	// Templates are embedded in the binary using go:embed directive
	// Organized by feature for better maintainability
	templateFiles := map[string]string{
		// Server templates
		"handlers":                  "server/handlers.go.tmpl",
		"routes":                    "server/routes.go.tmpl",
		"models":                    "server/models.go.tmpl",
		"openapi":                   "server/openapi.go.tmpl",
		"openapiExtensions":         "server/openapi_extensions.go.tmpl",
		"export":                    "server/export.go.tmpl",
		"import":                    "server/import.go.tmpl",
		"authzClassifier":           "server/authz_classifier.go.tmpl",
		"authzClassifierCreateOnce": "server/authz_classifier_create_once.go.tmpl",
		"authzModel":                "authz/model.conf.tmpl",
		"authzPolicy":               "authz/policy.csv.tmpl",
		"authzGrouping":             "authz/grouping.csv.tmpl",

		// Client templates
		"client":        "client/client.go.tmpl",
		"clientModels":  "client/models.go.tmpl",
		"clientCmd":     "client/cmd.go.tmpl",
		"clientVersion": "client/version.go.tmpl",

		// Server version template
		"serverVersion": "server/version.go.tmpl",

		// Storage templates
		"storage":             "storage/file.go.tmpl",
		"storageEnt":          "storage/ent.go.tmpl",
		"entAdapter":          "storage/adapter.go.tmpl",
		"entAdapterDedicated": "storage/adapter_dedicated.go.tmpl",
		"generate":            "storage/generate.go.tmpl",
		"entQueries":          "storage/ent_queries.go.tmpl",
		"entTransactions":     "storage/ent_transactions.go.tmpl",
		"storageEntRevisions": "storage/ent_revisions.go.tmpl",

		// Ent schema templates
		"entSchemaResource":          "ent/schema/resource.go.tmpl",
		"entSchemaResourceDedicated": "ent/schema/resource_dedicated.go.tmpl",
		"entSchemaLabel":             "ent/schema/label.go.tmpl",
		"entSchemaAnnotation":        "ent/schema/annotation.go.tmpl",
		"entSchemaRevisionSeries":    "ent/schema/revision_series.go.tmpl",
		"entSchemaRevisionRecord":    "ent/schema/revision_record.go.tmpl",

		// Middleware templates
		"middlewareValidation":  "middleware/validation.go.tmpl",
		"middlewareConditional": "middleware/conditional.go.tmpl",
		"middlewareVersioning":  "middleware/versioning.go.tmpl",
		"eventBus":              "middleware/event-bus.go.tmpl",
		"metrics":               "middleware/metrics.go.tmpl",

		"features":       "server/features.go.tmpl",
		"runtimeHelpers": "init/runtime_helpers.go.tmpl",
		"authHelpers":    "init/auth_helpers.go.tmpl",

		// Init templates (for regeneration)
		"init/metrics_helpers.go.tmpl": "init/metrics_helpers.go.tmpl",

		// Reconciliation templates
		"reconciler":             "reconciliation/reconciler.go.tmpl",
		"reconcilerStub":         "reconciliation/stub.go.tmpl",
		"reconcilerRegistration": "reconciliation/registration.go.tmpl",
		"eventHandlers":          "reconciliation/event-handlers.go.tmpl",

		// API Versioning templates
		"typesHub":   "apiversion/types_hub.gotmpl",
		"typesSpoke": "apiversion/types_spoke.gotmpl",
		"versionReg": "apiversion/register.gotmpl",
	}

	g.Templates = make(map[string]*template.Template)
	for name, filename := range templateFiles {
		// embed.FS paths always require forward slashes, even on Windows.
		// path.Join always uses "/" and thus should be used for internal paths,
		// whereas filepath.Join uses the OS-native separator.
		templatePath := path.Join("templates", filename)

		// Read template content from embedded filesystem
		content, err := embeddedTemplates.ReadFile(templatePath)
		if err != nil {
			return fmt.Errorf("failed to read embedded template %s: %w", templatePath, err)
		}

		// Parse template with functions
		tmpl, err := template.New(name).Funcs(templateFuncs).Parse(string(content))
		if err != nil {
			return fmt.Errorf("failed to parse template %s: %w", templatePath, err)
		}
		g.Templates[name] = tmpl
	}

	return nil
}

// GenerateHandlers generates REST API handlers for all resources
func (g *Generator) GenerateHandlers() error {
	mode, err := validation.ResolveMode(g.Config.ValidationEnabled, g.Config.ValidationMode)
	if err != nil {
		return err
	}
	g.Config.ValidationMode = string(mode)
	fmt.Printf("🛠️  Generating handlers...\n")
	for _, resource := range g.Resources {
		var buf bytes.Buffer
		data := g.templateData(resource, "server/handlers.go.tmpl")

		if err := g.Templates["handlers"].Execute(&buf, data); err != nil {
			return fmt.Errorf("failed to execute handlers template for %s: %w", resource.Name, err)
		}

		formatted, err := format.Source(buf.Bytes())
		if err != nil {
			return fmt.Errorf("failed to format generated code for %s: %w", resource.Name, err)
		}

		filename := filepath.Join(g.OutputDir, fmt.Sprintf("%s_handlers_generated.go", strings.ToLower(resource.Name)))
		written, err := g.writeGeneratedFile(filename, formatted)
		if err != nil {
			return fmt.Errorf("failed to write handlers file for %s: %w", resource.Name, err)
		}

		if written {
			fmt.Printf("  ✓ Generated %s\n", filename)
		}
	}

	return nil
}

// GenerateMiddleware generates middleware components based on configuration
func (g *Generator) GenerateMiddleware() error {
	mode, err := validation.ResolveMode(g.Config.ValidationEnabled, g.Config.ValidationMode)
	if err != nil {
		return err
	}
	g.Config.ValidationMode = string(mode)
	g.Config.ValidationEnabled = mode != validation.Disabled
	fmt.Printf("⚙️  Generating middleware...\n")

	// Middleware directory
	middlewareDir := filepath.Join("internal", "middleware")
	if err := os.MkdirAll(middlewareDir, 0755); err != nil {
		return fmt.Errorf("failed to create middleware directory: %w", err)
	}

	// Generate validation middleware if enabled
	if g.Config.ValidationEnabled {
		data := g.middlewareData("middleware/validation.go.tmpl")
		if err := g.generateMiddlewareFile("middlewareValidation", "validation_middleware_generated.go", middlewareDir, data); err != nil {
			return err
		}
	}

	// Generate conditional middleware if enabled
	if g.Config.ConditionalEnabled {
		data := g.middlewareData("middleware/conditional.go.tmpl")
		if err := g.generateMiddlewareFile("middlewareConditional", "conditional_middleware_generated.go", middlewareDir, data); err != nil {
			return err
		}
	}

	// Generate versioning middleware if enabled
	if g.Config.VersioningEnabled {
		data := g.middlewareData("middleware/versioning.go.tmpl")
		if err := g.generateMiddlewareFile("middlewareVersioning", "versioning_middleware_generated.go", middlewareDir, data); err != nil {
			return err
		}
	}

	// Generate event bus if enabled
	if g.Config.EventsEnabled {
		data := g.middlewareData("middleware/event-bus.go.tmpl")
		if err := g.generateMiddlewareFile("eventBus", "event_bus_generated.go", middlewareDir, data); err != nil {
			return err
		}
	}

	return nil
}

// GenerateMetrics generates Prometheus metrics instrumentation if enabled
func (g *Generator) GenerateMetrics() error {
	serverDir := filepath.Join("cmd", "server")
	metricsFile := filepath.Join(serverDir, "metrics_generated.go")

	if !g.Config.MetricsEnabled {
		// Remove metrics_generated.go (contains Metrics type and implementation)
		if _, err := os.Stat(metricsFile); err == nil {
			if err := os.Remove(metricsFile); err != nil {
				return fmt.Errorf("failed to remove metrics file: %w", err)
			}
			fmt.Printf("  ✓ Removed %s (metrics disabled)\n", metricsFile)
		}

		// Generate stub metrics_helpers_generated.go that returns nil
		fmt.Printf("📊 Generating metrics stub (metrics disabled)...\n")

		if err := os.MkdirAll(serverDir, 0755); err != nil {
			return fmt.Errorf("failed to create server directory: %w", err)
		}

		helpersData := map[string]interface{}{
			"FabricaVersion": g.Version,
			"GeneratedAt":    time.Now().UTC().Format(time.RFC3339),
			"CopyrightYear":  time.Now().Year(),
			"ModulePath":     g.ModulePath,
			"ProjectName":    g.PackageName,
			"MetricsEnabled": false, // Pass to template for stub generation
		}

		if err := g.generateMetricsHelpers(serverDir, helpersData); err != nil {
			return err
		}

		return nil
	}

	fmt.Printf("📊 Generating metrics instrumentation...\n")

	if err := os.MkdirAll(serverDir, 0755); err != nil {
		return fmt.Errorf("failed to create server directory: %w", err)
	}

	data := g.middlewareData("middleware/metrics.go.tmpl")
	if err := g.generateMiddlewareFile("metrics", "metrics_generated.go", serverDir, data); err != nil {
		return err
	}

	helpersData := map[string]interface{}{
		"FabricaVersion": g.Version,
		"GeneratedAt":    time.Now().UTC().Format(time.RFC3339),
		"CopyrightYear":  time.Now().Year(),
		"ModulePath":     g.ModulePath,
		"ProjectName":    g.PackageName,
		"MetricsEnabled": true, // Pass to template for real implementation
	}

	if err := g.generateMetricsHelpers(serverDir, helpersData); err != nil {
		return err
	}

	return nil
}

func (g *Generator) generateMetricsHelpers(outputDir string, data interface{}) error {
	tmpl, ok := g.Templates["init/metrics_helpers.go.tmpl"]
	if !ok {
		return fmt.Errorf("metrics helpers template not found")
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute metrics helpers template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format metrics helpers code: %w", err)
	}

	outputPath := filepath.Join(outputDir, "metrics_helpers_generated.go")
	if _, err := g.writeGeneratedFile(outputPath, formatted); err != nil {
		return fmt.Errorf("failed to write metrics helpers file: %w", err)
	}

	fmt.Printf("  ✓ Generated %s\n", outputPath)
	return nil
}

// generateMiddlewareFile generates a single middleware file from a template
func (g *Generator) generateMiddlewareFile(templateName, filename, outputDir string, data interface{}) error {
	var buf bytes.Buffer

	if err := g.Templates[templateName].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute %s template: %w", templateName, err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated %s code: %w", templateName, err)
	}

	fullPath := filepath.Join(outputDir, filename)
	written, err := g.writeGeneratedFile(fullPath, formatted)
	if err != nil {
		return fmt.Errorf("failed to write %s file: %w", templateName, err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", fullPath)
	}
	return nil
}

// GenerateClient generates API client library
func (g *Generator) GenerateClient() error {
	fmt.Printf("🔌 Generating client library...\n")
	var buf bytes.Buffer
	// Ensure output directory exists
	if err := os.MkdirAll(g.OutputDir, 0755); err != nil {
		return fmt.Errorf("failed to create output directory: %w", err)
	}
	data := g.globalTemplateData("client/client.go.tmpl")

	if err := g.Templates["client"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute client template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated client code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "client_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write client file: %w", err)
	}

	// Always show client generation output (not just in verbose mode)
	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateModels generates request/response models
func (g *Generator) GenerateModels() error {
	fmt.Printf("📊 Generating models...\n")
	var buf bytes.Buffer

	data := g.globalTemplateData("server/models.go.tmpl")

	if err := g.Templates["models"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute models template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated models code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "models_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write models file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateRoutes generates route registration code
func (g *Generator) GenerateRoutes() error {
	if err := g.ValidateTypeIDPrefixes(); err != nil {
		return err
	}
	fmt.Printf("🛣️  Generating routes...\n")
	var buf bytes.Buffer
	data := g.globalTemplateData("server/routes.go.tmpl")

	if err := g.Templates["routes"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute routes template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated routes code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "routes_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write routes file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateAuthZClassifier generates the default and user-editable AuthZ classifiers.
func (g *Generator) GenerateAuthZClassifier() error {
	if !g.Config.WithAuth {
		return nil
	}

	fmt.Printf("🔐 Generating AuthZ classifier...\n")

	generatedFilename := filepath.Join(g.OutputDir, "authz_classifier_generated.go")
	if err := g.executeTemplate("authzClassifier", generatedFilename, g.globalTemplateData("server/authz_classifier.go.tmpl")); err != nil {
		return fmt.Errorf("failed to generate authz classifier: %w", err)
	}

	createOnceFilename := filepath.Join(g.OutputDir, "authz_classifier.go")
	if _, err := os.Stat(createOnceFilename); os.IsNotExist(err) {
		if err := g.executeTemplate("authzClassifierCreateOnce", createOnceFilename, g.globalTemplateData("server/authz_classifier_create_once.go.tmpl")); err != nil {
			return fmt.Errorf("failed to generate authz classifier stub: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("failed to stat authz classifier stub: %w", err)
	}

	return nil
}

// GenerateAuthZStarterFiles generates starter Casbin artifacts for TokenSmith AuthZ.
func (g *Generator) GenerateAuthZStarterFiles() error {
	if !g.Config.WithAuth {
		return nil
	}

	fmt.Printf("📜 Generating starter AuthZ policy files...\n")

	authzDir := "authz"
	if err := os.MkdirAll(authzDir, 0755); err != nil {
		return fmt.Errorf("failed to create authz directory: %w", err)
	}

	files := []struct {
		templateName string
		templatePath string
		outputPath   string
	}{
		{templateName: "authzModel", templatePath: "authz/model.conf.tmpl", outputPath: filepath.Join(authzDir, "model.conf")},
		{templateName: "authzPolicy", templatePath: "authz/policy.csv.tmpl", outputPath: filepath.Join(authzDir, "policy.csv")},
		{templateName: "authzGrouping", templatePath: "authz/grouping.csv.tmpl", outputPath: filepath.Join(authzDir, "grouping.csv")},
	}

	for _, file := range files {
		if _, err := os.Stat(file.outputPath); os.IsNotExist(err) {
			if err := g.executeTemplate(file.templateName, file.outputPath, g.globalTemplateData(file.templatePath)); err != nil {
				return fmt.Errorf("failed to generate %s: %w", file.outputPath, err)
			}
		} else if err != nil {
			return fmt.Errorf("failed to stat %s: %w", file.outputPath, err)
		}
	}

	return nil
}

// GenerateClientCmd generates a Cobra-based CLI client
func (g *Generator) GenerateClientCmd() error {
	fmt.Printf("⚡ Generating CLI client...\n")
	var buf bytes.Buffer
	data := g.globalTemplateData("client/cmd.go.tmpl")
	data["PackageName"] = "main" // CLI is always package main

	if err := g.Templates["clientCmd"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute client-cmd template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated client-cmd code: %w", err)
	}

	// CLI goes to cmd/client, not the OutputDir (which is pkg/client)
	cliDir := filepath.Join("cmd", "client")
	if err := os.MkdirAll(cliDir, 0755); err != nil {
		return fmt.Errorf("failed to create CLI directory: %w", err)
	}

	filename := filepath.Join(cliDir, "main.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write client-cmd file: %w", err)
	}

	// Always show client generation output (not just in verbose mode)
	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateServerVersion generates the server version command
func (g *Generator) GenerateServerVersion() error {
	var buf bytes.Buffer
	data := g.globalTemplateData("server/version.go.tmpl")
	data["PackageName"] = "main"

	if err := g.Templates["serverVersion"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute server-version template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated server-version code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "version_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write server-version file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateClientVersion generates the client version command
func (g *Generator) GenerateClientVersion() error {
	var buf bytes.Buffer
	data := g.globalTemplateData("client/version.go.tmpl")
	data["PackageName"] = "main"

	if err := g.Templates["clientVersion"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute client-version template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated client-version code: %w", err)
	}

	cliDir := filepath.Join("cmd", "client")
	if err := os.MkdirAll(cliDir, 0755); err != nil {
		return fmt.Errorf("failed to create CLI directory: %w", err)
	}

	filename := filepath.Join(cliDir, "version_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write client-version file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	return nil
}

// GenerateOpenAPI generates OpenAPI specification code
func (g *Generator) GenerateOpenAPI() error {
	mode, err := validation.ResolveMode(g.Config.ValidationEnabled, g.Config.ValidationMode)
	if err != nil {
		return err
	}
	g.Config.ValidationMode = string(mode)
	fmt.Printf("📋 Generating OpenAPI specification...\n")
	var buf bytes.Buffer
	data := g.globalTemplateData("server/openapi.go.tmpl")

	if err := g.Templates["openapi"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute openapi template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated openapi code: %w", err)
	}

	filename := filepath.Join(g.OutputDir, "openapi_generated.go")
	written, err := g.writeGeneratedFile(filename, formatted)
	if err != nil {
		return fmt.Errorf("failed to write openapi file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", filename)
	}

	// Generate the user-editable extensions stub only if it doesn't already exist
	extStubFilename := filepath.Join(g.OutputDir, "openapi_extensions.go")
	if _, err := os.Stat(extStubFilename); os.IsNotExist(err) {
		var extBuf bytes.Buffer
		extData := g.globalTemplateData("server/openapi_extensions.go.tmpl")
		if err := g.Templates["openapiExtensions"].Execute(&extBuf, extData); err != nil {
			return fmt.Errorf("failed to execute openapi extensions template: %w", err)
		}
		extFormatted, err := format.Source(extBuf.Bytes())
		if err != nil {
			return fmt.Errorf("failed to format openapi extensions stub: %w", err)
		}
		if _, err := g.writeGeneratedFile(extStubFilename, extFormatted); err != nil {
			return fmt.Errorf("failed to write openapi extensions stub: %w", err)
		}
		fmt.Printf("  ✓ Generated %s\n", extStubFilename)
	}

	return nil
}

// GenerateEntSchemas generates Ent schema files for resource storage
//
// This generates:
//   - Generic resource.go schema (for resources without annotations)
//   - Dedicated per-resource schemas (for resources with storage=dedicated)
//   - Label and Annotation schemas (for metadata)
func (g *Generator) GenerateEntSchemas() error {
	if g.StorageType != "ent" {
		return nil
	}

	fmt.Printf("🗄️  Generating Ent schemas...\n")

	schemaDir := filepath.Join("internal", "storage", "ent", "schema")
	if err := os.MkdirAll(schemaDir, 0755); err != nil {
		return fmt.Errorf("failed to create ent schema directory: %w", err)
	}

	if err := g.executeTemplate("entSchemaResource", filepath.Join(schemaDir, "resource.go"), nil); err != nil {
		return err
	}

	if err := g.executeTemplate("entSchemaLabel", filepath.Join(schemaDir, "label.go"), nil); err != nil {
		return err
	}

	if err := g.executeTemplate("entSchemaAnnotation", filepath.Join(schemaDir, "annotation.go"), nil); err != nil {
		return err
	}
	if g.revisioningEnabled() {
		if err := g.executeTemplate("entSchemaRevisionSeries", filepath.Join(schemaDir, "revisionseries.go"), nil); err != nil {
			return err
		}
		if err := g.executeTemplate("entSchemaRevisionRecord", filepath.Join(schemaDir, "revisionrecord.go"), nil); err != nil {
			return err
		}
	}

	for _, resource := range g.Resources {
		if resource.Annotations == nil || resource.Annotations.StorageMode != annotations.StorageModeDedicated {
			continue
		}
		if err := g.validateDedicatedEntResource(resource); err != nil {
			return err
		}

		req := g.emitRequest(
			EmitterKindEntSchema,
			resource,
			"entSchemaResourceDedicated",
			"ent/schema/resource_dedicated.go.tmpl",
			filepath.Join(schemaDir, strings.ToLower(resource.Name)+".go"),
		)

		if err := g.emitResource(EmitterKindEntSchema, req); err != nil {
			return fmt.Errorf("generate dedicated schema for %s: %w", resource.Name, err)
		}

		fmt.Printf("  ✓ Generated dedicated schema for %s\n", resource.Name)
	}

	return nil
}

func (g *Generator) validateDedicatedEntResource(resource ResourceMetadata) error {
	annots := resource.Annotations
	jsonFields := make(map[string]bool)
	for _, field := range normalizeSpecFields(resource.SpecFields) {
		if field.EntType == "" {
			return fmt.Errorf("resource %s field %s: unsupported dedicated Ent field type %q", resource.Name, field.Name, field.Type)
		}
		if field.EntType == "json" {
			jsonFields[field.Name] = true
		}
		if annots.SpecFields != nil {
			annots.SpecFields[field.Name] = true
		}
		fieldAnnots := annots.Fields[field.Name]
		if fieldAnnots == nil {
			continue
		}
		if entNillable(field) && fieldAnnots.NotNull {
			return fmt.Errorf("resource %s field %s: notnull is not supported on pointer fields", resource.Name, field.Name)
		}
		// A default would replace an omitted nil, so nil could not round-trip.
		if field.EntType == "bool_ptr" && fieldAnnots.Default != "" {
			return fmt.Errorf("resource %s field %s: default is not supported on pointer fields", resource.Name, field.Name)
		}
		if field.EntType == "json" {
			switch {
			case fieldAnnots.Unique || fieldAnnots.Index != nil:
				return fmt.Errorf("resource %s field %s: index and unique are not supported on JSON-stored fields", resource.Name, field.Name)
			case fieldAnnots.Default != "":
				return fmt.Errorf("resource %s field %s: default is not supported on JSON-stored fields", resource.Name, field.Name)
			// A nil value clears the column, which NOT NULL would reject.
			case fieldAnnots.NotNull:
				return fmt.Errorf("resource %s field %s: notnull is not supported on JSON-stored fields", resource.Name, field.Name)
			}
		}
		if fieldAnnots.FieldType == "" {
			fieldAnnots.FieldType = field.Type
		}
		if fieldAnnots.Storage == nil {
			continue
		}
		switch fieldAnnots.Storage.Type {
		case annotations.StorageTypeEncrypted:
			return fmt.Errorf("resource %s field %s: encrypted storage is not emitted yet", resource.Name, field.Name)
		case annotations.StorageTypeHashed:
			if fieldAnnots.Storage.Hash != nil && fieldAnnots.Storage.Hash.Algorithm == annotations.HashAlgorithmArgon2 {
				return fmt.Errorf("resource %s field %s: argon2 hashing is not emitted yet", resource.Name, field.Name)
			}
		}
	}

	for _, index := range annots.Indexes {
		if index == nil {
			continue
		}
		for _, name := range index.Fields {
			if jsonFields[name] {
				return fmt.Errorf("resource %s field %s: index and unique are not supported on JSON-stored fields", resource.Name, name)
			}
		}
	}

	if err := annotations.ValidateForDatabase(annots, g.DBDriver); err != nil {
		return fmt.Errorf("validate dedicated Ent annotations for %s: %w", resource.Name, err)
	}

	seenColumns := make(map[string]bool)
	seenNames := map[string]bool{"ID": true}
	for _, column := range dedicatedMetadataColumns {
		seenColumns[column] = true
		seenNames[entGoName(column)] = true
	}
	for _, field := range resource.SpecFields {
		for _, r := range field.JSONName {
			if r > 127 {
				return fmt.Errorf("resource %s field %s: non-ASCII JSON name %q is not supported by Ent v0.14.6 identifiers", resource.Name, field.Name, field.JSONName)
			}
		}
		column := entColumnName(field)
		name := entGoName(column)
		if !token.IsIdentifier(column) || !token.IsExported(name) || seenNames[name] || seenColumns[column] {
			return fmt.Errorf("resource %s field %s: JSON name %q maps to Ent field %q, an invalid or colliding Ent identifier %q", resource.Name, field.Name, field.JSONName, column, name)
		}
		seenNames[name] = true
		seenColumns[column] = true
	}

	return nil
}

// emitRequest assembles the context handed to an emitter for one resource.
//
// Template data is merged with the common fields here, so a custom emitter that
// executes req.Template gets identical output to the built-in one.
func (g *Generator) emitRequest(kind EmitterKind, resource ResourceMetadata, templateName, templatePath, defaultPath string) EmitRequest {
	annots := resource.Annotations
	if annots == nil {
		annots = annotations.NewResourceAnnotations()
	}

	return EmitRequest{
		Kind:        kind,
		Resource:    resource,
		Annotations: annots,
		StorageType: g.StorageType,
		DBDriver:    g.DBDriver,
		ModulePath:  g.ModulePath,
		PackageName: g.PackageName,
		DefaultPath: defaultPath,
		Template:    g.Templates[templateName],
		Data:        g.mergeCommonTemplateData(templateName, g.templateData(resource, templatePath)),
	}
}

// GenerateEntAdapter generates the adapter layer between Fabrica resources and Ent entities
//
// This generates:
//   - Generic adapter (ent_adapter.go) for resources without dedicated storage
//   - Per-resource dedicated adapters (ent_adapter_token.go) for resources with storage=dedicated
func (g *Generator) GenerateEntAdapter() error {
	if g.StorageType != "ent" {
		return nil
	}

	fmt.Printf("🔗 Generating Ent adapters...\n")

	storageDir := filepath.Join("internal", "storage")
	if err := os.MkdirAll(storageDir, 0755); err != nil {
		return fmt.Errorf("failed to create storage directory: %w", err)
	}

	var buf bytes.Buffer
	data := g.globalTemplateData("storage/adapter.go.tmpl")

	if err := g.Templates["entAdapter"].Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute ent adapter template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("failed to format generated ent adapter code: %w", err)
	}

	adapterPath := filepath.Join(storageDir, "ent_adapter.go")
	written, err := g.writeGeneratedFile(adapterPath, formatted)
	if err != nil {
		return fmt.Errorf("failed to write ent adapter file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", adapterPath)
	}

	for _, resource := range g.Resources {
		if resource.Annotations != nil && resource.Annotations.StorageMode == annotations.StorageModeDedicated {
			if err := g.generateDedicatedAdapter(resource); err != nil {
				return fmt.Errorf("generate dedicated adapter for %s: %w", resource.Name, err)
			}
		}
	}

	if err := g.executeTemplate("generate", filepath.Join(storageDir, "generate.go"), nil); err != nil {
		return fmt.Errorf("failed to generate generate.go: %w", err)
	}

	return nil
}

// generateDedicatedAdapter generates a dedicated adapter for a single resource
func (g *Generator) generateDedicatedAdapter(resource ResourceMetadata) error {
	if err := g.validateDedicatedEntResource(resource); err != nil {
		return err
	}

	var buf bytes.Buffer
	data := g.templateData(resource, "storage/adapter_dedicated.go.tmpl")

	if err := g.Templates["entAdapterDedicated"].Execute(&buf, data); err != nil {
		return fmt.Errorf("execute template: %w", err)
	}

	formatted, err := format.Source(buf.Bytes())
	if err != nil {
		return fmt.Errorf("format code: %w", err)
	}

	adapterPath := filepath.Join("internal", "storage", fmt.Sprintf("ent_adapter_%s.go", strings.ToLower(resource.Name)))
	written, err := g.writeGeneratedFile(adapterPath, formatted)
	if err != nil {
		return fmt.Errorf("write file: %w", err)
	}

	if written {
		fmt.Printf("  ✓ Generated dedicated adapter for %s\n", resource.Name)
	}

	return nil
}

// GenerateEntHelpers generates additional Ent-based helper code (queries, transactions)
func (g *Generator) GenerateEntHelpers() error {
	if g.StorageType != "ent" {
		return nil
	}

	fmt.Printf("🧰 Generating Ent helpers (queries, transactions)...\n")

	// internal/storage directory
	storageDir := filepath.Join("internal", "storage")
	if err := os.MkdirAll(storageDir, 0755); err != nil {
		return fmt.Errorf("failed to create storage directory: %w", err)
	}

	// ent_queries_generated.go
	if err := g.executeTemplate("entQueries", filepath.Join(storageDir, "ent_queries_generated.go"), g.globalTemplateData("storage/ent_queries.go.tmpl")); err != nil {
		return fmt.Errorf("failed to generate ent queries: %w", err)
	}

	// ent_transactions_generated.go
	if err := g.executeTemplate("entTransactions", filepath.Join(storageDir, "ent_transactions_generated.go"), g.globalTemplateData("storage/ent_transactions.go.tmpl")); err != nil {
		return fmt.Errorf("failed to generate ent transactions: %w", err)
	}
	if g.revisioningEnabled() {
		if err := g.executeTemplate("storageEntRevisions", filepath.Join(storageDir, "ent_revisions_generated.go"), g.globalTemplateData("storage/ent_revisions.go.tmpl")); err != nil {
			return fmt.Errorf("failed to generate ent revision storage: %w", err)
		}
	}

	return nil
}

func (g *Generator) revisioningEnabled() bool {
	for _, resource := range g.Resources {
		if resource.RevisioningEnabled {
			return true
		}
	}
	return false
}

// GenerateExportCommand generates the server export subcommand
func (g *Generator) GenerateExportCommand() error {
	fmt.Printf("📤 Generating export command...\n")

	outputPath := filepath.Join(g.OutputDir, "export.go")
	data := g.globalTemplateData("server/export.go.tmpl")

	if err := g.executeTemplate("export", outputPath, data); err != nil {
		return fmt.Errorf("failed to generate export command: %w", err)
	}

	fmt.Printf("  ✓ Generated %s\n", outputPath)
	return nil
}

// GenerateImportCommand generates the server import subcommand
func (g *Generator) GenerateImportCommand() error {
	fmt.Printf("📥 Generating import command...\n")

	outputPath := filepath.Join(g.OutputDir, "import.go")
	data := g.globalTemplateData("server/import.go.tmpl")

	if err := g.executeTemplate("import", outputPath, data); err != nil {
		return fmt.Errorf("failed to generate import command: %w", err)
	}

	fmt.Printf("  ✓ Generated %s\n", outputPath)
	return nil
}

// executeTemplate executes a template and writes formatted output to a file
func (g *Generator) executeTemplate(templateName, outputPath string, data interface{}) error {
	tmpl, exists := g.Templates[templateName]
	if !exists {
		return fmt.Errorf("template %s not found", templateName)
	}

	// If no data provided, create basic version data
	if data == nil {
		data = g.commonTemplateData(templateName)
	} else if dataMap, ok := data.(map[string]interface{}); ok {
		data = g.mergeCommonTemplateData(templateName, dataMap)
	}

	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return fmt.Errorf("failed to execute template %s: %w", templateName, err)
	}

	// Skip formatting for non-Go files
	var output []byte
	if filepath.Ext(outputPath) == ".go" {
		formatted, err := format.Source(buf.Bytes())
		if err != nil {
			return fmt.Errorf("failed to format generated code for %s: %w", outputPath, err)
		}
		output = formatted
	} else {
		output = buf.Bytes()
	}

	written, err := g.writeGeneratedFile(outputPath, output)
	if err != nil {
		return fmt.Errorf("failed to write file %s: %w", outputPath, err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", outputPath)
	}

	return nil
}

// renderTemplate executes a parsed template against data and returns the raw
// result. Formatting and writing are deliberately separate so an emitter can
// post-process rendered output before it is written.
func renderTemplate(tmpl *template.Template, data interface{}) ([]byte, error) {
	var buf bytes.Buffer
	if err := tmpl.Execute(&buf, data); err != nil {
		return nil, fmt.Errorf("failed to execute template %s: %w", tmpl.Name(), err)
	}

	return buf.Bytes(), nil
}

// writeEmittedFile formats and writes one file produced by an emitter, using
// exactly the same pipeline as executeTemplate so built-in and custom emitters
// are indistinguishable downstream.
func (g *Generator) writeEmittedFile(file EmittedFile, emitterName string) error {
	if file.Path == "" {
		return fmt.Errorf("emitter %s returned a file with an empty path", emitterName)
	}

	output := file.Content
	if filepath.Ext(file.Path) == ".go" {
		formatted, err := format.Source(file.Content)
		if err != nil {
			return fmt.Errorf("emitter %s produced invalid Go for %s: %w", emitterName, file.Path, err)
		}
		output = formatted
	}

	if dir := filepath.Dir(file.Path); dir != "." {
		if err := os.MkdirAll(dir, 0755); err != nil {
			return fmt.Errorf("create directory for %s: %w", file.Path, err)
		}
	}

	written, err := g.writeGeneratedFile(file.Path, output)
	if err != nil {
		return fmt.Errorf("failed to write file %s: %w", file.Path, err)
	}

	if written {
		fmt.Printf("  ✓ Generated %s\n", file.Path)
	}

	return nil
}

// emitResource resolves the emitter for a kind and writes everything it
// produces for one resource.
func (g *Generator) emitResource(kind EmitterKind, req EmitRequest) error {
	emitter := g.emitterFor(kind)
	if emitter == nil {
		return fmt.Errorf("no emitter registered for kind %q", kind)
	}

	files, err := emitter.Emit(req)
	if err != nil {
		return fmt.Errorf("emitter %s: %w", emitter.Name(), err)
	}

	for _, file := range files {
		if err := g.writeEmittedFile(file, emitter.Name()); err != nil {
			return err
		}
	}

	return nil
}

// GenerateAPIVersions generates hub/spoke versioned types based on apis.yaml configuration
// This is an optional feature - if apis.yaml doesn't exist, this is a no-op
func (g *Generator) GenerateAPIVersions() error {
	// Check if apis.yaml exists
	if _, err := os.Stat("apis.yaml"); os.IsNotExist(err) {
		return nil // Optional feature - skip if not configured
	}

	// Parse apis.yaml for groups and versions
	data, err := os.ReadFile("apis.yaml")
	if err != nil {
		return fmt.Errorf("failed to read apis.yaml: %w", err)
	}

	// Minimal schema for apis.yaml used by codegen
	type apisGroup struct {
		Name           string   `yaml:"name"`
		StorageVersion string   `yaml:"storageVersion"`
		Versions       []string `yaml:"versions"`
		Resources      []string `yaml:"resources"`
	}
	type apisConfig struct {
		Groups []apisGroup `yaml:"groups"`
	}

	var cfg apisConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return fmt.Errorf("failed to parse apis.yaml: %w", err)
	}

	if len(cfg.Groups) == 0 {
		return nil // nothing to generate
	}

	fmt.Printf("🔄 Generating API version registry...\n")

	// Build template data for version registry
	type regGroup struct {
		Name           string
		StorageVersion string
		Spokes         []string
		Resources      []string
	}
	var groups []regGroup
	for _, g := range cfg.Groups {
		groups = append(groups, regGroup{
			Name:           g.Name,
			StorageVersion: g.StorageVersion,
			Spokes:         g.Versions,
			Resources:      g.Resources,
		})
	}

	dataMap := g.mergeCommonTemplateData("apiversion/register.gotmpl", map[string]interface{}{
		"Groups": groups,
	})

	// Ensure output directory exists
	outDir := filepath.Join("pkg", "apiversion")
	if err := os.MkdirAll(outDir, 0755); err != nil {
		return fmt.Errorf("failed to create apiversion directory: %w", err)
	}

	// Write registry initializer
	outputPath := filepath.Join(outDir, "registry_generated.go")
	if err := g.executeTemplate("versionReg", outputPath, dataMap); err != nil {
		return fmt.Errorf("failed to generate version registry: %w", err)
	}

	if err := ensureSPDXHeader(outputPath, "Copyright © 2025 OpenCHAMI a Series of LF Projects, LLC", "MIT"); err != nil {
		return fmt.Errorf("failed to ensure SPDX header for version registry: %w", err)
	}

	return nil
}

func ensureSPDXHeader(path, copyright, license string) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}

	content := string(b)
	if strings.Contains(content, "PDX-License-Identifier:") {
		return nil
	}

	insertAfter := "// Generated at:"
	idx := strings.Index(content, insertAfter)
	if idx == -1 {
		return fmt.Errorf("generated header marker %q not found", insertAfter)
	}

	lineEnd := strings.Index(content[idx:], "\n")
	if lineEnd == -1 {
		return fmt.Errorf("generated header line ending not found")
	}

	insertPos := idx + lineEnd + 1
	spdx := fmt.Sprintf("// SPDX-FileCopyrightText: %s\n// SPDX-License-Identifier: %s\n", copyright, license)
	updated := content[:insertPos] + spdx + content[insertPos:]

	return os.WriteFile(path, []byte(updated), 0644)
}

// formatJSONValue formats a value appropriately for JSON based on its type
func formatJSONValue(goType, value string) string {
	// Handle various Go types
	switch {
	case strings.Contains(goType, "int") || strings.Contains(goType, "float") || strings.Contains(goType, "bool"):
		// Numeric and boolean types don't need quotes
		return value
	case strings.Contains(goType, "[]"):
		// Array types
		return fmt.Sprintf(`["%s"]`, value)
	case strings.Contains(goType, "map["):
		// Map types
		return fmt.Sprintf(`{"%s": "value"}`, value)
	default:
		// String and other types need quotes
		return fmt.Sprintf(`"%s"`, value)
	}
}

// extractProjectName extracts a project name from the module path
func (g *Generator) extractProjectName() string {
	// Extract the last component of the module path
	parts := strings.Split(g.ModulePath, "/")
	if len(parts) > 0 {
		projectName := parts[len(parts)-1]
		// Clean up the name - replace common characters with underscores for env vars
		return strings.ReplaceAll(strings.ReplaceAll(projectName, "-", "_"), ".", "_")
	}
	return "app" // fallback
}

func (g *Generator) extractServiceName() string {
	parts := strings.Split(g.ModulePath, "/")
	if len(parts) > 0 && parts[len(parts)-1] != "" {
		return parts[len(parts)-1]
	}
	return "app"
}

// Template functions
var templateFuncs = template.FuncMap{
	"toLower":    strings.ToLower,
	"toUpper":    strings.ToUpper,
	"title":      cases.Title(language.English).String,
	"trimPrefix": strings.TrimPrefix,
	"replace": func(old, newStr, s string) string {
		return strings.ReplaceAll(s, old, newStr)
	},
	"split": func(sep, s string) []string {
		return strings.Split(s, sep)
	},
	"goString": strconv.Quote,
	"entIndexType": func(indexType interface{}) string {
		return strings.ToUpper(fmt.Sprint(indexType))
	},
	"entSetter":        entSetter,
	"entNillable":      entNillable,
	"entFieldName":     entFieldName,
	"isDedicated":      isDedicatedResource,
	"hasHashedStorage": hasHashedStorage,
	"hasDedicated": func(resources []ResourceMetadata) bool {
		for _, r := range resources {
			if isDedicatedResource(r) {
				return true
			}
		}
		return false
	},
	"entSetExpr":               entSetExpr,
	"resourceSetExpr":          resourceSetExpr,
	"optionalSpecCondition":    optionalSpecCondition,
	"hasOptionalSpecCondition": hasOptionalSpecCondition,
	"last": func(s []string) string {
		if len(s) == 0 {
			return ""
		}
		return s[len(s)-1]
	},
	"camelCase": func(s string) string {
		if len(s) == 0 {
			return s
		}
		return strings.ToLower(s[:1]) + s[1:]
	},
	"specToJSON": func(fields []SpecField) string {
		if len(fields) == 0 {
			return `{"name": "example"}`
		}

		var parts []string
		for _, f := range fields {
			// Format the value based on type
			value := formatJSONValue(f.Type, f.ExampleValue)
			parts = append(parts, fmt.Sprintf(`"%s": %s`, f.JSONName, value))
		}
		return "{" + strings.Join(parts, ", ") + "}"
	},
	"specToJSONPretty": func(fields []SpecField) string {
		if len(fields) == 0 {
			return `{
    "name": "example"
  }`
		}

		var parts []string
		for _, f := range fields {
			value := formatJSONValue(f.Type, f.ExampleValue)
			parts = append(parts, fmt.Sprintf(`    "%s": %s`, f.JSONName, value))
		}
		return "{\n" + strings.Join(parts, ",\n") + "\n  }"
	},
}
