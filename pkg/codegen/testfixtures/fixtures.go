// Copyright © 2026 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

// Package testfixtures contains test fixtures for the codegen package.
package testfixtures

import (
	"encoding/json"
	"time"

	"github.com/openchami/fabrica/pkg/resource"
)

// MappedToken exercises dedicated Ent schema and adapter type mappings.
type MappedToken struct {
	resource.Resource
	Spec MappedTokenSpec `json:"spec"`
}

// MappedPort is a nested struct stored in a dedicated JSON column.
type MappedPort struct {
	Name   string `json:"name"`
	Number int    `json:"number,omitempty"`
}

// MappedExtras is embedded in MappedTokenSpec, so its fields are promoted to
// the top level of the Spec's JSON.
type MappedExtras struct {
	Notes   []string    `json:"notes,omitempty"`
	Primary *MappedPort `json:"primary,omitempty"`
}

// MappedTokenSpec contains the supported mapped field type matrix.
type MappedTokenSpec struct {
	Subject        string            `json:"subject" validate:"required"`
	UsageCount     int               `json:"times_used"`
	Revoked        bool              `json:"revoked"`
	SequenceNumber int64             `json:"apiKey"`
	Weight         float64           `json:"weight"`
	TTL            time.Duration     `json:"ttl"`
	IssuedAt       time.Time         `json:"creation_instant" validate:"required"`
	ConsumedAt     *time.Time        `json:"expiry_instant"`
	Enabled        *bool             `json:"enabled"`
	Scopes         []string          `json:"scopes"`
	Fingerprint    []byte            `json:"fingerprint"`
	ReplayAttempts []time.Time       `json:"replay_attempts"`
	Labels         map[string]string `json:"labels"`
	Location       MappedPort        `json:"location"`
	Owner          *MappedPort       `json:"owner"`
	Ports          []MappedPort      `json:"ports"`
	PortRefs       []*MappedPort     `json:"port_refs,omitempty"`
	Extra          any               `json:"extra"`
	Count          json.Number       `json:"count,omitempty"`
	Raw            json.RawMessage   `json:"raw,omitempty"`
	MappedExtras
}

// AliasSubject is a named string fixture for adapter conversion tests.
type AliasSubject string

// AliasUsageCount is a named int fixture for adapter conversion tests.
type AliasUsageCount int

// AliasRevoked is a named bool fixture for adapter conversion tests.
type AliasRevoked bool

// AliasSequenceNumber is a named int64 fixture for adapter conversion tests.
type AliasSequenceNumber int64

// AliasWeight is a named float64 fixture for adapter conversion tests.
type AliasWeight float64

// AliasToken exercises generated adapters for named scalar field aliases.
type AliasToken struct {
	resource.Resource
	Spec AliasTokenSpec `json:"spec"`
}

// AliasTokenSpec contains named scalar field aliases used by codegen tests.
type AliasTokenSpec struct {
	Subject        AliasSubject        `json:"subject" validate:"required"`
	UsageCount     AliasUsageCount     `json:"usage_count"`
	Revoked        AliasRevoked        `json:"revoked"`
	SequenceNumber AliasSequenceNumber `json:"sequence_number"`
	Weight         AliasWeight         `json:"weight"`
}

// ReservedToken exercises dedicated Spec fields whose JSON names collide with
// Ent's implicit ID or Fabrica's dedicated metadata columns.
type ReservedToken struct {
	resource.Resource
	Spec ReservedTokenSpec `json:"spec"`
}

// ReservedTokenSpec contains JSON names reserved by dedicated Ent schemas.
type ReservedTokenSpec struct {
	ID     string `json:"ID"`
	Name   string `json:"Name"`
	Kind   string `json:"kind"`
	Secret string `json:"uid"`
}

// WidgetSpec is the desired state of a Widget.
type WidgetSpec struct {
	Name string `json:"name"`
	Size int    `json:"size"`
}

// WidgetStatus is the observed state of a Widget.
type WidgetStatus struct {
	Phase string `json:"phase,omitempty"`
}

// Widget models a resource the way a real service does: embedding
// resource.Resource, which supplies APIVersion, Kind and Metadata.
//
// The generated adapter expects that embedded type in non-versioned mode. A
// resource declaring those fields directly, without the embed, produces an
// adapter that references fields the resource does not have, which compiles
// in fabrica and fails only in the generated project.
type Widget struct {
	resource.Resource
	Spec   WidgetSpec   `json:"spec"`
	Status WidgetStatus `json:"status"`
}

// BadWidgetSpec intentionally contains an unsupported JSON field for adapter
// error-path tests.
type BadWidgetSpec struct {
	Broken chan int `json:"broken"`
}

// BadWidgetStatus is present so the generated generic adapter can compile the
// same status-handling code path as normal resources.
type BadWidgetStatus struct{}

// BadWidget exercises ToEntResource marshal-error handling.
type BadWidget struct {
	resource.Resource
	Spec   BadWidgetSpec   `json:"spec"`
	Status BadWidgetStatus `json:"status"`
}

// VersionedWidget exercises generic adapter generation when project API
// versioning is enabled.
type VersionedWidget struct {
	APIVersion string            `json:"apiVersion"`
	Kind       string            `json:"kind"`
	Metadata   resource.Metadata `json:"metadata"`
	Spec       WidgetSpec        `json:"spec"`
	Status     WidgetStatus      `json:"status"`
}

// GetUID returns the fixture metadata UID for generated storage helpers.
func (v *VersionedWidget) GetUID() string {
	return v.Metadata.UID
}
