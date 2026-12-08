package schemav2validator

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/beckn-one/beckn-onix/pkg/model"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/stretchr/testify/assert"
)

// Schemas for the JSON-LD key tests (issue #974). Each one is the shape of a
// published schema that names @context or @type in its required list.
const jsonldKeysSchema = `openapi: 3.1.0
info:
  title: JSON-LD key schemas
  version: 1.0.0
components:
  schemas:
    CodedValue:
      type: object
      required: ["@context", "@type", code]
      properties:
        "@context":
          type: string
          format: uri
        "@type":
          type: string
        code:
          type: string
    ServiceCategory:
      allOf:
        - $ref: "#/components/schemas/CodedValue"
        - type: object
          properties:
            "@type":
              const: ServiceCategory
    Credential:
      oneOf:
        - type: object
          required: ["@context", type]
          properties:
            type:
              type: array
              items:
                type: string
        - type: object
          additionalProperties: false
          required: [label, url, mimeType]
          properties:
            label:
              type: string
            url:
              type: string
            mimeType:
              type: string
    MeterDataRequestCredential:
      allOf:
        - $ref: "#/components/schemas/Credential"
        - type: object
          properties:
            issuer:
              type: string
    PlainType:
      type: object
      additionalProperties: false
      required: [field1]
      properties:
        field1:
          type: string
`

func validateWithJSONLDSchema(t *testing.T, typeName string, data map[string]interface{}) error {
	t.Helper()
	f, err := os.CreateTemp("", "jsonld-schema-*.yaml")
	assert.NoError(t, err)
	defer os.Remove(f.Name())
	_, err = f.WriteString(jsonldKeysSchema)
	assert.NoError(t, err)
	f.Close()

	obj := referencedObject{Path: "message.test", Context: f.Name(), Type: typeName, Data: data}
	return newSchemaCache(10).validateReferencedObject(context.Background(), obj, time.Hour, 30*time.Second, nil, false)
}

func TestValidateReferencedObject_JSONLDKeys(t *testing.T) {
	tests := []struct {
		name    string
		typ     string
		data    map[string]interface{}
		wantErr bool
	}{
		{
			name: "@context and @type required directly",
			typ:  "CodedValue",
			data: map[string]interface{}{"@context": "https://schema.example.org/ServiceCoordination/v2.1/context.jsonld", "@type": "CodedValue", "code": "507"},
		},
		{
			name: "@context and @type required through allOf",
			typ:  "ServiceCategory",
			data: map[string]interface{}{"@context": "https://schema.example.org/ServiceCoordination/v2.1/context.jsonld", "@type": "ServiceCategory", "code": "SC-01"},
		},
		{
			name:    "through allOf, a real field missing still fails",
			typ:     "ServiceCategory",
			data:    map[string]interface{}{"@context": "https://schema.example.org/ServiceCoordination/v2.1/context.jsonld", "@type": "ServiceCategory"},
			wantErr: true,
		},
		{
			name:    "through allOf, a value of the wrong type still fails",
			typ:     "ServiceCategory",
			data:    map[string]interface{}{"@context": "https://schema.example.org/ServiceCoordination/v2.1/context.jsonld", "@type": "ServiceCategory", "code": 507},
			wantErr: true,
		},
		{
			name: "oneOf branch reached through allOf requires @context",
			typ:  "MeterDataRequestCredential",
			data: map[string]interface{}{"@context": "https://schema.example.org/MeterDataRequestCredential/v0.6/context.jsonld", "@type": "MeterDataRequestCredential", "type": []interface{}{"VerifiableCredential"}, "issuer": "did:web:example.com"},
		},
		{
			name: "oneOf: the branch that forbids extra keys still matches without them",
			typ:  "Credential",
			data: map[string]interface{}{"@context": "https://schema.example.org/Credential/v2.0/context.jsonld", "@type": "Credential", "label": "Licence", "url": "https://example.com/l.pdf", "mimeType": "application/pdf"},
		},
		{
			name:    "oneOf: an object matching neither branch still fails",
			typ:     "Credential",
			data:    map[string]interface{}{"@context": "https://schema.example.org/Credential/v2.0/context.jsonld", "@type": "Credential", "foo": "bar"},
			wantErr: true,
		},
		{
			name: "schema that does not declare the keys, additionalProperties false",
			typ:  "PlainType",
			data: map[string]interface{}{"@context": "https://schema.example.org/PlainType/v1/context.jsonld", "@type": "PlainType", "field1": "v"},
		},
		{
			name:    "schema that does not declare the keys still rejects unknown fields",
			typ:     "PlainType",
			data:    map[string]interface{}{"@context": "https://schema.example.org/PlainType/v1/context.jsonld", "@type": "PlainType", "field1": "v", "extra": 1},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateWithJSONLDSchema(t, tt.typ, tt.data)
			if tt.wantErr {
				assert.Error(t, err)
			} else {
				assert.NoError(t, err)
			}
		})
	}
}

// A schema that never mentions @context/@type keeps today's error unchanged:
// the object is validated without the JSON-LD keys only.
func TestValidateReferencedObject_JSONLDKeys_UndeclaredKeepsStrippedError(t *testing.T) {
	err := validateWithJSONLDSchema(t, "PlainType", map[string]interface{}{"@context": "x", "@type": "PlainType"})
	assert.Error(t, err)
	schemaErrors := []model.Error{}
	(&schemav2Validator{}).extractSchemaErrors(err, &schemaErrors)
	if len(schemaErrors) == 0 || schemaErrors[0].Code != "SCH_REQUIRED_FIELD_MISSING" {
		t.Errorf("Code = %+v, want SCH_REQUIRED_FIELD_MISSING", schemaErrors)
	}
}

// A CodedValue whose @context names a coding authority, not a schema pack, is
// still picked up as a domain object and still fails to load a schema. This
// change does not alter that; see issue #974.
func TestValidateReferencedObject_CodedValueAuthorityContextStillFails(t *testing.T) {
	authority := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		w.Write([]byte("<html><body>Local Government Directory</body></html>"))
	}))
	defer authority.Close()

	obj := referencedObject{
		Path:    "message.test",
		Context: authority.URL + "/",
		Type:    "LGDDistrict",
		Data:    map[string]interface{}{"@context": authority.URL + "/", "@type": "LGDDistrict", "code": "507"},
	}
	err := newSchemaCache(10).validateReferencedObject(context.Background(), obj, time.Hour, 30*time.Second, nil, false)
	becknErr, ok := err.(*model.Error)
	if !ok || becknErr.Code != "SCH_SCHEMA_ADAPTATION_FAILED" {
		t.Errorf("err = %+v (%T), want *model.Error with Code=SCH_SCHEMA_ADAPTATION_FAILED", err, err)
	}
}

func TestDeclaresJSONLDKeys(t *testing.T) {
	str := openapi3.NewStringSchema()
	tests := []struct {
		name string
		s    *openapi3.Schema
		want bool
	}{
		{"nil", nil, false},
		{"no mention", &openapi3.Schema{Properties: openapi3.Schemas{"a": str.NewRef()}, Required: []string{"a"}}, false},
		{"@context in properties", &openapi3.Schema{Properties: openapi3.Schemas{"@context": str.NewRef()}}, true},
		{"@type in required", &openapi3.Schema{Required: []string{"@type"}}, true},
		{"through allOf", &openapi3.Schema{AllOf: openapi3.SchemaRefs{(&openapi3.Schema{Required: []string{"@context"}}).NewRef()}}, true},
		{"in a oneOf branch", &openapi3.Schema{OneOf: openapi3.SchemaRefs{(&openapi3.Schema{}).NewRef(), (&openapi3.Schema{Required: []string{"@context"}}).NewRef()}}, true},
		{"in an anyOf branch", &openapi3.Schema{AnyOf: openapi3.SchemaRefs{(&openapi3.Schema{Properties: openapi3.Schemas{"@type": str.NewRef()}}).NewRef()}}, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, declaresJSONLDKeys(tt.s))
		})
	}

	// A schema that reaches itself through allOf must not loop.
	self := &openapi3.Schema{}
	self.AllOf = openapi3.SchemaRefs{self.NewRef()}
	assert.False(t, declaresJSONLDKeys(self))
}

// When both passes fail for a schema that declares the keys, the error comes
// from the as-sent pass and names the real problem, not a missing @context.
func TestValidateReferencedObject_JSONLDKeys_ErrorNamesRealProblem(t *testing.T) {
	err := validateWithJSONLDSchema(t, "ServiceCategory", map[string]interface{}{
		"@context": "https://schema.example.org/ServiceCoordination/v2.1/context.jsonld", "@type": "ServiceCategory"})
	assert.Error(t, err)
	schemaErrors := []model.Error{}
	(&schemav2Validator{}).extractSchemaErrors(err, &schemaErrors)
	if assert.NotEmpty(t, schemaErrors) {
		assert.True(t, strings.HasPrefix(schemaErrors[0].Message, `property "code" is missing`), schemaErrors[0].Message)
	}
	assert.Contains(t, err.Error(), `"/code"`)
	assert.NotContains(t, err.Error(), `"/@context": property "@context" is missing`)
}

// Records what is reported for an object meant for the closed oneOf branch
// (additionalProperties false, keys not listed) that is missing mimeType. Accept
// and reject are unchanged; only the field named in the error can differ.
func TestValidateReferencedObject_JSONLDKeys_ClosedOneOfBranchRejects(t *testing.T) {
	err := validateWithJSONLDSchema(t, "Credential", map[string]interface{}{
		"@context": "https://schema.example.org/Credential/v2.0/context.jsonld", "@type": "Credential",
		"label": "Licence", "url": "https://example.com/l.pdf"})
	assert.Error(t, err)
	schemaErrors := []model.Error{}
	(&schemav2Validator{}).extractSchemaErrors(err, &schemaErrors)
	t.Logf("error: %v", err)
	t.Logf("extracted: %+v", schemaErrors)
}
