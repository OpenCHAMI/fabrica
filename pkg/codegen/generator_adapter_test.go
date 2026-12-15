// Copyright © 2025 OpenCHAMI a Series of LF Projects, LLC
//
// SPDX-License-Identifier: MIT

package codegen

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/openchami/fabrica/pkg/annotations"
	"github.com/openchami/fabrica/pkg/codegen/testfixtures"
)

func TestGenerateEntAdapterDedicated(t *testing.T) {
	tmpDir := t.TempDir()

	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	}()

	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("change to temp directory: %v", err)
	}

	gen := NewGenerator(tmpDir, "test", "github.com/test/project")
	gen.StorageType = "ent"
	gen.DBDriver = "postgres"

	if err := gen.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates failed: %v", err)
	}

	type TokenSpec struct {
		Value       string `json:"value"`
		DisplayName string `json:"display_name"`
	}

	type Token struct {
		Spec TokenSpec
	}

	if err := gen.RegisterResource(&Token{}); err != nil {
		t.Fatalf("RegisterResource failed: %v", err)
	}

	annots := annotations.NewResourceAnnotations()
	annots.IsResource = true
	annots.StorageMode = annotations.StorageModeDedicated

	valueAnnots := annotations.NewFieldAnnotations("Value")
	valueAnnots.Storage = &annotations.StorageConfig{
		Type: annotations.StorageTypeHashed,
		Hash: &annotations.HashConfig{
			Algorithm: annotations.HashAlgorithmBcrypt,
			Cost:      12,
		},
	}
	valueAnnots.Sensitive = true
	valueAnnots.Immutable = true
	annots.Fields["Value"] = valueAnnots

	nameAnnots := annotations.NewFieldAnnotations("DisplayName")
	nameAnnots.Index = &annotations.IndexConfig{
		Type: annotations.IndexTypeBTree,
	}
	annots.Fields["DisplayName"] = nameAnnots

	gen.SetResourceAnnotations("Token", annots)

	if err := gen.GenerateEntAdapter(); err != nil {
		t.Fatalf("GenerateEntAdapter failed: %v", err)
	}

	genericAdapter := filepath.Join("internal", "storage", "ent_adapter.go")
	if _, err := os.Stat(genericAdapter); os.IsNotExist(err) {
		t.Fatal("expected generic ent_adapter.go to exist")
	}

	dedicatedAdapter := filepath.Join("internal", "storage", "ent_adapter_token.go")
	if _, err := os.Stat(dedicatedAdapter); os.IsNotExist(err) {
		t.Fatalf("expected dedicated adapter %s to exist", dedicatedAdapter)
	}

	content, err := os.ReadFile(dedicatedAdapter)
	if err != nil {
		t.Fatalf("read adapter file: %v", err)
	}

	adapterStr := string(content)

	if !strings.Contains(adapterStr, "ToEntToken") {
		t.Error("expected ToEntToken function")
	}

	if !strings.Contains(adapterStr, "FromEntToken") {
		t.Error("expected FromEntToken function")
	}

	if !strings.Contains(adapterStr, "UpdateTokenFromResource") {
		t.Error("expected UpdateTokenFromResource function")
	}

	if !strings.Contains(adapterStr, "QueryTokenByName") {
		t.Error("expected QueryTokenByName function")
	}

	if !strings.Contains(adapterStr, "is immutable") {
		t.Error("expected immutability comment for Value field")
	}
}

func TestGeneratedDedicatedAdapterMappedTypesRoundTrip(t *testing.T) {
	if testing.Short() {
		t.Skip("skipping generated adapter integration test in short mode")
	}

	tmpDir := t.TempDir()
	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	}()
	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("change to temp directory: %v", err)
	}

	writeMappedTypesModule(t, origDir, tmpDir)

	gen := NewGenerator(tmpDir, "test", "github.com/openchami/fabrica")
	gen.StorageType = "ent"
	gen.DBDriver = "sqlite3"
	if err := gen.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates failed: %v", err)
	}
	if err := gen.RegisterResource(&testfixtures.MappedToken{}); err != nil {
		t.Fatalf("RegisterResource failed: %v", err)
	}
	if err := gen.RegisterResource(&testfixtures.AliasToken{}); err != nil {
		t.Fatalf("RegisterResource AliasToken failed: %v", err)
	}
	annots := annotations.NewResourceAnnotations()
	annots.IsResource = true
	annots.StorageMode = annotations.StorageModeDedicated
	annots.Fields["IssuedAt"] = annotations.NewFieldAnnotations("IssuedAt")
	annots.Fields["ConsumedAt"] = annotations.NewFieldAnnotations("ConsumedAt")
	annots.Fields["Scopes"] = annotations.NewFieldAnnotations("Scopes")
	annots.Fields["Fingerprint"] = annotations.NewFieldAnnotations("Fingerprint")
	annots.Fields["ReplayAttempts"] = annotations.NewFieldAnnotations("ReplayAttempts")
	annots.Fields["Labels"] = annotations.NewFieldAnnotations("Labels")
	gen.SetResourceAnnotations("MappedToken", annots)
	aliasAnnots := annotations.NewResourceAnnotations()
	aliasAnnots.IsResource = true
	aliasAnnots.StorageMode = annotations.StorageModeDedicated
	aliasAnnots.Fields["Subject"] = annotations.NewFieldAnnotations("Subject")
	aliasAnnots.Fields["UsageCount"] = annotations.NewFieldAnnotations("UsageCount")
	aliasAnnots.Fields["Revoked"] = annotations.NewFieldAnnotations("Revoked")
	aliasAnnots.Fields["SequenceNumber"] = annotations.NewFieldAnnotations("SequenceNumber")
	aliasAnnots.Fields["Weight"] = annotations.NewFieldAnnotations("Weight")
	gen.SetResourceAnnotations("AliasToken", aliasAnnots)
	if err := gen.RegisterResource(&testfixtures.ReservedToken{}); err != nil {
		t.Fatalf("RegisterResource ReservedToken failed: %v", err)
	}
	reservedAnnots := annotations.NewResourceAnnotations()
	reservedAnnots.IsResource = true
	reservedAnnots.StorageMode = annotations.StorageModeDedicated
	reservedAnnots.Fields["ID"] = &annotations.FieldAnnotations{FieldName: "ID", Unique: true, Index: &annotations.IndexConfig{Type: annotations.IndexTypeBTree}}
	reservedAnnots.Fields["Secret"] = &annotations.FieldAnnotations{FieldName: "Secret", Storage: &annotations.StorageConfig{
		Type: annotations.StorageTypeHashed,
		Hash: &annotations.HashConfig{Algorithm: annotations.HashAlgorithmSHA256},
	}}
	reservedAnnots.Indexes = []*annotations.CompositeIndex{{Fields: []string{"Name", "Kind"}, Unique: true, Type: annotations.IndexTypeBTree}}
	gen.SetResourceAnnotations("ReservedToken", reservedAnnots)

	if err := gen.GenerateEntSchemas(); err != nil {
		t.Fatalf("GenerateEntSchemas failed: %v", err)
	}
	if err := gen.GenerateEntAdapter(); err != nil {
		t.Fatalf("GenerateEntAdapter failed: %v", err)
	}
	for _, path := range []string{
		filepath.Join(tmpDir, "internal", "storage", "ent_adapter.go"),
		filepath.Join(tmpDir, "internal", "storage", "generate.go"),
	} {
		if err := os.Remove(path); err != nil {
			t.Fatalf("remove generic generated file %s: %v", path, err)
		}
	}

	runInDir(t, tmpDir, "go", "run", "-mod=mod", "entgo.io/ent/cmd/ent", "generate", "./internal/storage/ent/schema")
	runInDir(t, tmpDir, "go", "mod", "tidy")
	writeMappedTypesRoundTripTest(t, tmpDir)
	runInDir(t, tmpDir, "go", "test", "./internal/storage")
}

func writeMappedTypesModule(t *testing.T, repoRoot string, dir string) {
	t.Helper()
	repoRoot = filepath.Clean(filepath.Join(repoRoot, "..", ".."))
	goMod := []byte("module github.com/openchami/fabrica\n\ngo " + repositoryGoVersion(t) + "\n\nrequire (\n\tentgo.io/ent v0.14.5\n\tgolang.org/x/tools v0.54.0 // indirect\n\tgithub.com/mattn/go-sqlite3 v1.14.32\n\tgithub.com/google/uuid v1.6.0\n\tgo.jetify.com/typeid/v2 v2.0.0-alpha.3\n)\n")
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), goMod, 0o644); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	copyDir(t, filepath.Join(repoRoot, "pkg", "resource"), filepath.Join(dir, "pkg", "resource"))
	copyDir(t, filepath.Join(repoRoot, "pkg", "uid"), filepath.Join(dir, "pkg", "uid"))
	copyDir(t, filepath.Join(repoRoot, "pkg", "storage"), filepath.Join(dir, "pkg", "storage"))
	copyDir(t, filepath.Join(repoRoot, "pkg", "codegen", "testfixtures"), filepath.Join(dir, "pkg", "codegen", "testfixtures"))
}

func writeMappedTypesRoundTripTest(t *testing.T, dir string) {
	t.Helper()
	testPath := filepath.Join(dir, "internal", "storage", "mapped_token_roundtrip_test.go")
	content := []byte(`package storage

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/openchami/fabrica/internal/storage/ent"
	"github.com/openchami/fabrica/internal/storage/ent/aliastoken"
	"github.com/openchami/fabrica/internal/storage/ent/mappedtoken"
	"github.com/openchami/fabrica/internal/storage/ent/reservedtoken"
	_ "github.com/openchami/fabrica/internal/storage/ent/runtime"
	"github.com/openchami/fabrica/pkg/codegen/testfixtures"
	"github.com/openchami/fabrica/pkg/resource"
	_ "github.com/mattn/go-sqlite3"
)

// specJSON returns the Spec as REST JSON would encode it. Timestamps are
// dropped because SQLite may return them in a different location.
func specJSON(t *testing.T, spec testfixtures.MappedTokenSpec) map[string]any {
	t.Helper()
	data, err := json.Marshal(spec)
	if err != nil {
		t.Fatalf("marshal spec: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal spec: %v", err)
	}
	for _, key := range []string{"creation_instant", "expiry_instant", "replay_attempts"} {
		delete(out, key)
	}
	return out
}

func assertSpecJSON(t *testing.T, stage string, got, want testfixtures.MappedTokenSpec) {
	t.Helper()
	if g, w := specJSON(t, got), specJSON(t, want); !reflect.DeepEqual(g, w) {
		t.Fatalf("%s spec JSON = %#v, want %#v", stage, g, w)
	}
}

func TestGeneratedDedicatedAdapterMappedTypesRoundTrip(t *testing.T) {
	ctx := context.Background()
	client, err := ent.Open("sqlite3", "file:ent?mode=memory&cache=shared&_fk=1")
	if err != nil {
		t.Fatalf("open ent client: %v", err)
	}
	defer client.Close()
	if err := client.Schema.Create(ctx); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	consumedAt := time.Date(2026, 8, 27, 10, 30, 0, 0, time.UTC)
	issuedAt := time.Date(2026, 8, 27, 9, 0, 0, 0, time.UTC)
	replayAttempts := []time.Time{issuedAt, consumedAt}
	token := &testfixtures.MappedToken{
		Resource: resource.Resource{
			APIVersion: "v1",
			Kind:       "MappedToken",
			Metadata: resource.Metadata{
				Name:            "mapped-token",
				UID:             "tok-1",
				CreatedAt:       issuedAt,
				UpdatedAt:       consumedAt,
			},
		},
		Spec: testfixtures.MappedTokenSpec{
			Subject:        "user-1",
			UsageCount:     7,
			Revoked:        true,
			SequenceNumber: 42,
			Weight:         3.5,
			TTL:            90 * time.Second,
			IssuedAt:       issuedAt,
			ConsumedAt:     &consumedAt,
			Enabled:        new(bool),
			Scopes:         []string{"read", "write"},
			Fingerprint:    []byte{1, 2, 3, 4},
			ReplayAttempts: replayAttempts,
			Labels:         map[string]string{"env": "test"},
			Location:       testfixtures.MappedPort{Name: "rack-1", Number: 4},
			Owner:          &testfixtures.MappedPort{Name: "owner"},
			Ports:          []testfixtures.MappedPort{},
			PortRefs:       []*testfixtures.MappedPort{{Name: "ref", Number: 2}, nil},
			Extra:          map[string]any{"mode": "auto", "sizes": []any{float64(1), true}},
			Count:          json.Number("12345678901234567890"),
			Raw:            json.RawMessage(` + "`" + `{"vendor":"x","list":[1,2]}` + "`" + `),
			MappedExtras: testfixtures.MappedExtras{
				Notes:   []string{"a", "b"},
				Primary: &testfixtures.MappedPort{Name: "eth0"},
			},
		},
	}

	token.Metadata.Labels = map[string]string{"team":"compute"}
    token.Metadata.Annotations = map[string]string{"note":"keep"}
    token.Status = map[string]interface{}{"phase":"ready"}
    token.SchemaVersion = "1.2"
	created, err := ToEntMappedToken(ctx, client, token)
	if err != nil {
		t.Fatalf("ToEntMappedToken: %v", err)
	}
	entity, err := created.Save(ctx)
	if err != nil {
		t.Fatalf("save mapped token: %v", err)
	}
	if entity.TTL != int64(90*time.Second) {
		t.Fatalf("entity TTL = %d, want %d", entity.TTL, int64(90*time.Second))
	}

	got, err := FromEntMappedToken(ctx, entity)
	if err != nil {
		t.Fatalf("FromEntMappedToken: %v", err)
	}
	if !reflect.DeepEqual(got.Metadata.Labels,token.Metadata.Labels) || !reflect.DeepEqual(got.Metadata.Annotations,token.Metadata.Annotations) || !reflect.DeepEqual(got.Status,token.Status) || got.SchemaVersion != token.SchemaVersion { t.Fatalf("envelope lost: %#v",got) }
    var stored map[string]interface{}
    if err:=json.Unmarshal(entity.Envelope,&stored);err!=nil {t.Fatal(err)}
    if _,ok:=stored["spec"];ok {t.Fatal("Spec duplicated into envelope")}
	if got.Spec.TTL != token.Spec.TTL {
		t.Fatalf("roundtrip TTL = %v, want %v", got.Spec.TTL, token.Spec.TTL)
	}
	if got.Spec.ConsumedAt == nil || !got.Spec.ConsumedAt.Equal(consumedAt) {
		t.Fatalf("roundtrip ConsumedAt = %v, want %v", got.Spec.ConsumedAt, consumedAt)
	}
	if got.Spec.Enabled == nil || *got.Spec.Enabled {
		t.Fatalf("roundtrip Enabled = %v, want pointer to false", got.Spec.Enabled)
	}
	if !reflect.DeepEqual(got.Spec.Scopes, token.Spec.Scopes) {
		t.Fatalf("roundtrip scopes = %#v, want %#v", got.Spec.Scopes, token.Spec.Scopes)
	}
	if !reflect.DeepEqual(got.Spec.Fingerprint, token.Spec.Fingerprint) {
		t.Fatalf("roundtrip fingerprint = %#v, want %#v", got.Spec.Fingerprint, token.Spec.Fingerprint)
	}
	if !reflect.DeepEqual(got.Spec.ReplayAttempts, token.Spec.ReplayAttempts) {
		t.Fatalf("roundtrip replay attempts = %#v, want %#v", got.Spec.ReplayAttempts, token.Spec.ReplayAttempts)
	}
	if !reflect.DeepEqual(got.Spec.Labels, token.Spec.Labels) {
		t.Fatalf("roundtrip labels = %#v, want %#v", got.Spec.Labels, token.Spec.Labels)
	}
	assertSpecJSON(t, "created", got.Spec, token.Spec)
	if got.Spec.Ports == nil {
		t.Fatal("empty Ports came back nil; REST JSON would change from [] to null")
	}

	updatedConsumedAt := consumedAt.Add(time.Hour)
	token.Spec.TTL = 5 * time.Minute
	token.Spec.ConsumedAt = &updatedConsumedAt
	enabled := true
	token.Spec.Enabled = &enabled
	token.Spec.Location.Name = "rack-2"
	token.Spec.Ports = append(token.Spec.Ports, testfixtures.MappedPort{Name: "p1", Number: 1})
	token.Spec.Extra = "now a string"
	token.Spec.Notes = nil
	update := client.MappedToken.UpdateOneID(entity.ID)
	if err := UpdateMappedTokenFromResource(ctx, update, token); err != nil {
		t.Fatalf("UpdateMappedTokenFromResource: %v", err)
	}
	if _, err := update.Save(ctx); err != nil {
		t.Fatalf("save updated token: %v", err)
	}
	updated, err := client.MappedToken.Query().Where(mappedtoken.UIDEQ("tok-1")).Only(ctx)
	if err != nil {
		t.Fatalf("query updated token: %v", err)
	}
	if updated.TTL != int64(5*time.Minute) {
		t.Fatalf("updated TTL = %d, want %d", updated.TTL, int64(5*time.Minute))
	}
	if updated.ExpiryInstant == nil || !updated.ExpiryInstant.Equal(updatedConsumedAt) {
		t.Fatalf("updated ConsumedAt = %v, want %v", updated.ExpiryInstant, updatedConsumedAt)
	}
	if updated.Enabled == nil || !*updated.Enabled {
		t.Fatalf("updated Enabled = %v, want pointer to true", updated.Enabled)
	}
	updatedResource, err := FromEntMappedToken(ctx, updated)
	if err != nil {
		t.Fatalf("FromEntMappedToken updated: %v", err)
	}
	assertSpecJSON(t, "updated", updatedResource.Spec, token.Spec)

	token.Spec.ConsumedAt = nil
	token.Spec.Enabled = nil
	token.Spec.Owner = nil
	token.Spec.Ports = nil
	token.Spec.PortRefs = nil
	token.Spec.Extra = nil
	token.Spec.Raw = nil
	token.Spec.MappedExtras = testfixtures.MappedExtras{}
	update = client.MappedToken.UpdateOneID(entity.ID)
	if err := UpdateMappedTokenFromResource(ctx, update, token); err != nil {
		t.Fatalf("UpdateMappedTokenFromResource clear consumed at: %v", err)
	}
	if _, err := update.Save(ctx); err != nil {
		t.Fatalf("save cleared token: %v", err)
	}
	cleared, err := client.MappedToken.Query().Where(mappedtoken.UIDEQ("tok-1")).Only(ctx)
	if err != nil {
		t.Fatalf("query cleared token: %v", err)
	}
	if cleared.ExpiryInstant != nil {
		t.Fatalf("cleared ConsumedAt = %v, want nil", cleared.ExpiryInstant)
	}
	clearedResource, err := FromEntMappedToken(ctx, cleared)
	if err != nil {
		t.Fatalf("FromEntMappedToken cleared: %v", err)
	}
	if clearedResource.Spec.Enabled != nil {
		t.Fatalf("cleared Enabled = %v, want nil", *clearedResource.Spec.Enabled)
	}
	assertSpecJSON(t, "cleared", clearedResource.Spec, token.Spec)
	if len(cleared.Owner) != 0 || len(cleared.Ports) != 0 || len(cleared.Extra) != 0 {
		t.Fatalf("cleared JSON columns still set: owner=%s ports=%s extra=%s", cleared.Owner, cleared.Ports, cleared.Extra)
	}
}

func TestGeneratedDedicatedAdapterAliasTypesRoundTrip(t *testing.T) {
	ctx := context.Background()
	client, err := ent.Open("sqlite3", "file:ent?mode=memory&cache=shared&_fk=1")
	if err != nil {
		t.Fatalf("open ent client: %v", err)
	}
	defer client.Close()
	if err := client.Schema.Create(ctx); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	now := time.Date(2026, 8, 27, 9, 0, 0, 0, time.UTC)
	token := &testfixtures.AliasToken{
		Resource: resource.Resource{
			APIVersion: "v1",
			Kind:       "AliasToken",
			Metadata: resource.Metadata{
				Name:      "alias-token",
				UID:       "alias-1",
				CreatedAt: now,
				UpdatedAt: now,
			},
		},
		Spec: testfixtures.AliasTokenSpec{
			Subject:        testfixtures.AliasSubject("user-1"),
			UsageCount:     testfixtures.AliasUsageCount(7),
			Revoked:        testfixtures.AliasRevoked(true),
			SequenceNumber: testfixtures.AliasSequenceNumber(42),
			Weight:         testfixtures.AliasWeight(3.5),
		},
	}

	created, err := ToEntAliasToken(ctx, client, token)
	if err != nil {
		t.Fatalf("ToEntAliasToken: %v", err)
	}
	entity, err := created.Save(ctx)
	if err != nil {
		t.Fatalf("save alias token: %v", err)
	}
	got, err := FromEntAliasToken(ctx, entity)
	if err != nil {
		t.Fatalf("FromEntAliasToken: %v", err)
	}
	if got.Spec != token.Spec {
		t.Fatalf("roundtrip alias spec = %#v, want %#v", got.Spec, token.Spec)
	}

	token.Spec.UsageCount = testfixtures.AliasUsageCount(11)
	token.Spec.Revoked = testfixtures.AliasRevoked(false)
	token.Spec.Weight = testfixtures.AliasWeight(4.25)
	update := client.AliasToken.UpdateOneID(entity.ID)
	if err := UpdateAliasTokenFromResource(ctx, update, token); err != nil {
		t.Fatalf("UpdateAliasTokenFromResource: %v", err)
	}
	if _, err := update.Save(ctx); err != nil {
		t.Fatalf("save updated alias token: %v", err)
	}
	updated, err := client.AliasToken.Query().Where(aliastoken.UIDEQ("alias-1")).Only(ctx)
	if err != nil {
		t.Fatalf("query updated alias token: %v", err)
	}
	got, err = FromEntAliasToken(ctx, updated)
	if err != nil {
		t.Fatalf("FromEntAliasToken updated: %v", err)
	}
	if got.Spec != token.Spec {
		t.Fatalf("updated alias spec = %#v, want %#v", got.Spec, token.Spec)
	}
}

func TestGeneratedDedicatedAdapterReservedNamesRoundTrip(t *testing.T) {
	ctx := context.Background()
	client, err := ent.Open("sqlite3", "file:reserved?mode=memory&cache=shared&_fk=1")
	if err != nil {
		t.Fatalf("open ent client: %v", err)
	}
	defer client.Close()
	if err := client.Schema.Create(ctx); err != nil {
		t.Fatalf("create schema: %v", err)
	}

	now := time.Date(2026, 12, 9, 9, 0, 0, 0, time.UTC)
	newToken := func(uid, id, name string) *testfixtures.ReservedToken {
		return &testfixtures.ReservedToken{
			Resource: resource.Resource{
				APIVersion: "v1",
				Kind:       "ReservedToken",
				Metadata:   resource.Metadata{Name: "meta-" + uid, UID: uid, CreatedAt: now, UpdatedAt: now},
			},
			Spec: testfixtures.ReservedTokenSpec{ID: id, Name: name, Kind: "Node", Secret: "plain"},
		}
	}
	save := func(token *testfixtures.ReservedToken) (*ent.ReservedToken, error) {
		create, err := ToEntReservedToken(ctx, client, token)
		if err != nil {
			t.Fatalf("ToEntReservedToken: %v", err)
		}
		return create.Save(ctx)
	}

	token := newToken("res-1", "x1000c0s0b0n0", "spec-name")
	entity, err := save(token)
	if err != nil {
		t.Fatalf("save reserved token: %v", err)
	}
	sum := sha256.Sum256([]byte("plain"))
	if entity.SpecID != token.Spec.ID || entity.SpecName != token.Spec.Name || entity.SpecKind != token.Spec.Kind || entity.SpecUID != hex.EncodeToString(sum[:]) {
		t.Fatalf("renamed Spec columns = %q %q %q %q", entity.SpecID, entity.SpecName, entity.SpecKind, entity.SpecUID)
	}
	if entity.UID != "res-1" || entity.Name != "meta-res-1" || entity.Kind != "ReservedToken" {
		t.Fatalf("metadata columns overwritten: uid=%q name=%q kind=%q", entity.UID, entity.Name, entity.Kind)
	}

	got, err := FromEntReservedToken(ctx, entity)
	if err != nil {
		t.Fatalf("FromEntReservedToken: %v", err)
	}
	want := token.Spec
	want.Secret = entity.SpecUID
	if got.Spec != want || got.Metadata.UID != "res-1" || got.Metadata.Name != "meta-res-1" || got.Kind != "ReservedToken" {
		t.Fatalf("roundtrip = %#v, want Spec %#v", got, want)
	}

	if _, err := save(newToken("res-2", token.Spec.ID, "other-name")); !ent.IsConstraintError(err) {
		t.Fatalf("duplicate Spec ID error = %v, want constraint error", err)
	}
	if _, err := save(newToken("res-3", "x1000c0s0b0n9", token.Spec.Name)); !ent.IsConstraintError(err) {
		t.Fatalf("duplicate Spec Name/Kind error = %v, want constraint error", err)
	}

	token.Spec.ID = "x1000c0s0b0n1"
	token.Spec.Name = "renamed"
	update := client.ReservedToken.UpdateOneID(entity.ID)
	if err := UpdateReservedTokenFromResource(ctx, update, token); err != nil {
		t.Fatalf("UpdateReservedTokenFromResource: %v", err)
	}
	if _, err := update.Save(ctx); err != nil {
		t.Fatalf("save updated reserved token: %v", err)
	}
	updated, err := client.ReservedToken.Query().Where(reservedtoken.SpecIDEQ("x1000c0s0b0n1")).Only(ctx)
	if err != nil {
		t.Fatalf("query updated reserved token: %v", err)
	}
	if updated.SpecName != "renamed" || updated.Name != "meta-res-1" || updated.SpecUID != entity.SpecUID {
		t.Fatalf("updated columns: spec name=%q name=%q spec uid=%q", updated.SpecName, updated.Name, updated.SpecUID)
	}
}
`)
	if err := os.WriteFile(testPath, content, 0o644); err != nil {
		t.Fatalf("write roundtrip test: %v", err)
	}
}

func runInDir(t *testing.T, dir string, name string, args ...string) {
	t.Helper()
	cmd := exec.Command(name, args...)
	if name == "go" {
		cmd = fixtureGoCommand(args...)
	}
	cmd.Dir = dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%s %s failed: %v\n%s", name, strings.Join(args, " "), err, output)
	}
}

func copyDir(t *testing.T, src, dst string) {
	t.Helper()
	entries, err := os.ReadDir(src)
	if err != nil {
		t.Fatalf("read dir %s: %v", src, err)
	}
	if err := os.MkdirAll(dst, 0o755); err != nil {
		t.Fatalf("create dir %s: %v", dst, err)
	}
	for _, entry := range entries {
		srcPath := filepath.Join(src, entry.Name())
		dstPath := filepath.Join(dst, entry.Name())
		if entry.IsDir() {
			copyDir(t, srcPath, dstPath)
			continue
		}
		data, err := os.ReadFile(srcPath)
		if err != nil {
			t.Fatalf("read file %s: %v", srcPath, err)
		}
		if err := os.WriteFile(dstPath, data, 0o644); err != nil {
			t.Fatalf("write file %s: %v", dstPath, err)
		}
	}
}

func TestGenerateEntAdapterGenericOnly(t *testing.T) {
	tmpDir := t.TempDir()

	origDir, err := os.Getwd()
	if err != nil {
		t.Fatalf("get working directory: %v", err)
	}
	defer func() {
		if err := os.Chdir(origDir); err != nil {
			t.Errorf("restore working directory: %v", err)
		}
	}()

	if err := os.Chdir(tmpDir); err != nil {
		t.Fatalf("change to temp directory: %v", err)
	}

	gen := NewGenerator(tmpDir, "test", "github.com/test/project")
	gen.StorageType = "ent"

	if err := gen.LoadTemplates(); err != nil {
		t.Fatalf("LoadTemplates failed: %v", err)
	}

	type DeviceSpec struct {
		Name string `json:"name"`
	}

	type Device struct {
		Spec DeviceSpec
	}

	if err := gen.RegisterResource(&Device{}); err != nil {
		t.Fatalf("RegisterResource failed: %v", err)
	}

	if err := gen.GenerateEntAdapter(); err != nil {
		t.Fatalf("GenerateEntAdapter failed: %v", err)
	}

	genericAdapter := filepath.Join("internal", "storage", "ent_adapter.go")
	if _, err := os.Stat(genericAdapter); os.IsNotExist(err) {
		t.Fatal("expected generic ent_adapter.go to exist")
	}

	dedicatedAdapter := filepath.Join("internal", "storage", "ent_adapter_device.go")
	if _, err := os.Stat(dedicatedAdapter); !os.IsNotExist(err) {
		t.Error("did not expect dedicated adapter for Device (no annotation)")
	}
}
