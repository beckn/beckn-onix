package schemav2validator

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/beckn-one/beckn-onix/pkg/log"
	"github.com/beckn-one/beckn-onix/pkg/model"
	"github.com/getkin/kin-openapi/openapi3"
)

func extractRelativeSchemaPath(u *url.URL) string {
	const marker = "/schema/"
	var pathPart string
	if idx := strings.LastIndex(u.Path, marker); idx != -1 {
		pathPart = u.Path[idx+len(marker):]
	} else {
		pathPart = strings.TrimPrefix(u.Path, "/")
	}

	var typeName string
	for _, seg := range strings.Split(pathPart, "/") {
		if seg == "" {
			continue
		}
		ext := filepath.Ext(seg)
		if ext == ".yaml" || ext == ".yml" || ext == ".json" || ext == ".jsonld" {
			continue
		}
		if isSchemaVersionSegment(seg) {
			continue
		}
		typeName = seg
	}
	return typeName + "/attributes.yaml"
}

// isSchemaVersionSegment returns true for path segments that are version identifiers
func isSchemaVersionSegment(s string) bool {
	if len(s) == 0 {
		return false
	}
	check := s
	if check[0] == 'v' || check[0] == 'V' {
		check = check[1:]
	}
	if len(check) == 0 {
		return false
	}
	for _, c := range check {
		if c != '.' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}

// ExtendedSchemaConfig holds configuration for referenced schema validation.
type ExtendedSchemaConfig struct {
	CacheTTL        int      // seconds, default 86400 (24h)
	MaxCacheSize    int      // default 100
	DownloadTimeout int      // seconds, default 30
	AllowedDomains  []string // whitelist (empty = all allowed)
	LocalSchemaPath string   // when non-empty, preload schemas from this directory; network is fallback
}

// referencedObject represents a domain-specific object with @context.
type referencedObject struct {
	Path    string
	Context string
	Type    string
	Data    map[string]interface{}
}

// schemaCache caches loaded domain schemas with LRU eviction.
type schemaCache struct {
	mu         sync.RWMutex
	schemas    map[string]*cachedDomainSchema
	rawSchemas map[string][]byte // preloaded raw YAML bytes
	maxSize    int
}

// cachedDomainSchema holds a cached domain schema with metadata.
type cachedDomainSchema struct {
	doc          *openapi3.T
	loadedAt     time.Time
	expiresAt    time.Time
	lastAccessed time.Time
	accessCount  int64
}

func rawSchemaKey(rel string) string {
	parts := strings.SplitN(filepath.ToSlash(rel), "/", 3)
	if len(parts) == 3 {
		return parts[0] + "/" + parts[2]
	}
	return filepath.ToSlash(rel)
}

func preloadSchemasToCache(ctx context.Context, c *schemaCache, baseDir string) error {
	count := 0
	err := filepath.WalkDir(baseDir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() || !strings.HasSuffix(path, ".yaml") {
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return fmt.Errorf("failed to read %s: %w", path, readErr)
		}
		rel, relErr := filepath.Rel(baseDir, path)
		if relErr != nil {
			return fmt.Errorf("failed to compute relative path for %s: %w", path, relErr)
		}
		key := rawSchemaKey(rel)
		c.mu.Lock()
		c.rawSchemas[key] = data
		c.mu.Unlock()
		count++
		log.Debugf(ctx, "Preloaded schema to memory: %s", key)
		return nil
	})
	if err != nil {
		return fmt.Errorf("schema preload failed: %w", err)
	}
	if count == 0 {
		log.Warnf(ctx, "No schemas loaded from %s — expected layout: TypeName/attributes.yaml", baseDir)
	} else {
		log.Infof(ctx, "Preloaded %d schemas to memory from %s", count, baseDir)
	}
	return nil
}

// validateExtendedSchemas validates all objects with @context against their schemas.
func (v *schemav2Validator) validateExtendedSchemas(ctx context.Context, body interface{}) error {
	// Extract "message" object - scan inside message
	bodyMap, ok := body.(map[string]interface{})
	if !ok {
		return fmt.Errorf("body is not a valid JSON object")
	}

	// message is absent in an asynchronous error callback ({context, error});
	// there is then nothing to validate here. Whether a body must carry
	// message or error is checked by validateCallbackEnvelope.
	message := bodyMap["message"]

	// Find all objects with @context
	objects := findReferencedObjects(message, "message")

	if len(objects) == 0 {
		log.Debugf(ctx, "No domain-specific objects with @context found, skipping Extended Schema validation")
		return nil
	}

	log.Debugf(ctx, "Found %d domain-specific objects with @context for Extended Schema validation", len(objects))

	// Get config with defaults
	ttl := 86400 * time.Second // 24 hours default
	timeout := 30 * time.Second
	var allowedDomains []string

	refConfig := v.config.ExtendedSchemaConfig
	if refConfig.CacheTTL > 0 {
		ttl = time.Duration(refConfig.CacheTTL) * time.Second
	}
	if refConfig.DownloadTimeout > 0 {
		timeout = time.Duration(refConfig.DownloadTimeout) * time.Second
	}
	allowedDomains = refConfig.AllowedDomains

	log.Debugf(ctx, "Extended Schema config: ttl=%v, timeout=%v, allowedDomains=%v, localSchemaPath=%v",
		ttl, timeout, allowedDomains, refConfig.LocalSchemaPath)

	localSchema := refConfig.LocalSchemaPath != ""

	// Validate each object
	for _, obj := range objects {
		log.Debugf(ctx, "Validating object at path: %s, @context: %s, @type: %s",
			obj.Path, obj.Context, obj.Type)

		if err := v.schemaCache.validateReferencedObject(ctx, obj, ttl, timeout, allowedDomains, localSchema); err != nil {
			var schemaErrors []model.Error
			v.extractSchemaErrors(err, &schemaErrors)

			prefixSchemaErrorPaths(schemaErrors, obj.Path)

			return &model.SchemaValidationErr{Errors: schemaErrors}
		}
	}

	return nil
}

// prefixSchemaErrorPaths prefixes objPath onto each error's Details.Path,
// updating it in place when Details already exists so any other field (e.g.
// a chained Cause) set upstream is preserved rather than discarded.
func prefixSchemaErrorPaths(schemaErrors []model.Error, objPath string) {
	for i := range schemaErrors {
		prefixed := objPath
		if schemaErrors[i].Details != nil && schemaErrors[i].Details.Path != "" {
			prefixed = objPath + "." + schemaErrors[i].Details.Path
		}
		if schemaErrors[i].Details != nil {
			schemaErrors[i].Details.Path = prefixed
		} else {
			schemaErrors[i].Details = &model.ErrorDetails{Path: prefixed}
		}
	}
}

// newSchemaCache creates a new schema cache.
func newSchemaCache(maxSize int) *schemaCache {
	return &schemaCache{
		schemas:    make(map[string]*cachedDomainSchema),
		rawSchemas: make(map[string][]byte),
		maxSize:    maxSize,
	}
}

// hashURL creates a SHA256 hash of the URL for use as cache key.
func hashURL(urlStr string) string {
	hash := sha256.Sum256([]byte(urlStr))
	return hex.EncodeToString(hash[:])
}

// isValidSchemaPath validates if the schema path is safe to load.
func isValidSchemaPath(schemaPath string) bool {
	u, err := url.Parse(schemaPath)
	if err != nil {
		// Could be a simple file path
		return schemaPath != ""
	}
	// Support: http://, https://, file://, or no scheme (local path)
	return u.Scheme == "http" || u.Scheme == "https" ||
		u.Scheme == "file" || u.Scheme == ""
}

// get retrieves a cached schema and updates access tracking.
func (c *schemaCache) get(urlHash string) (*openapi3.T, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	cached, exists := c.schemas[urlHash]
	if !exists || time.Now().After(cached.expiresAt) {
		return nil, false
	}

	// Update access tracking
	cached.lastAccessed = time.Now()
	cached.accessCount++

	return cached.doc, true
}

// set stores a schema in the cache with TTL and LRU eviction.
func (c *schemaCache) set(urlHash string, doc *openapi3.T, ttl time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// LRU eviction if cache is full
	if len(c.schemas) >= c.maxSize {
		var oldest string
		var oldestTime time.Time
		for k, v := range c.schemas {
			if oldest == "" || v.lastAccessed.Before(oldestTime) {
				oldest, oldestTime = k, v.lastAccessed
			}
		}
		if oldest != "" {
			delete(c.schemas, oldest)
		}
	}

	c.schemas[urlHash] = &cachedDomainSchema{
		doc:          doc,
		loadedAt:     time.Now(),
		expiresAt:    time.Now().Add(ttl),
		lastAccessed: time.Now(),
		accessCount:  1,
	}
}

// cleanupExpired removes expired schemas from cache.
func (c *schemaCache) cleanupExpired() int {
	c.mu.Lock()
	defer c.mu.Unlock()

	now := time.Now()
	expired := make([]string, 0)

	for urlHash, cached := range c.schemas {
		if now.After(cached.expiresAt) {
			expired = append(expired, urlHash)
		}
	}

	for _, urlHash := range expired {
		delete(c.schemas, urlHash)
	}

	return len(expired)
}

func (c *schemaCache) loadSchemaFromPath(ctx context.Context, schemaPath string, ttl, timeout time.Duration, localSchema bool) (*openapi3.T, error) {
	urlHash := hashURL(schemaPath)

	u, parseErr := url.Parse(schemaPath)
	if parseErr != nil {
		return nil, fmt.Errorf("failed to parse schema URL %s: %w", schemaPath, parseErr)
	}

	loader := newFreshLoader()
	loader.Context = ctx

	var doc *openapi3.T
	var err error

	// Schema lookup chain:
	//   1. rawSchemas — in-memory preloaded schemas, keyed by TypeName/attributes.yaml (localSchema mode only)
	//   2. LRU schemaCache — previously parsed docs, keyed by URL hash
	//   3. Network — fetched from the @context URL (http/https) or local filesystem

	// Step 1: rawSchemas — preloaded local schemas, only consulted when localSchema is enabled.
	if localSchema {
		relPath := extractRelativeSchemaPath(u)
		c.mu.RLock()
		schemaBytes, ok := c.rawSchemas[relPath]
		c.mu.RUnlock()
		if ok {
			log.Debugf(ctx, "Loading from memory: %s -> %s", schemaPath, relPath)

			// $ref lookups: memory first, fresh-fetch fallback (bypasses global URIMapCache).
			loader.ReadFromURIFunc = func(l *openapi3.Loader, refURL *url.URL) ([]byte, error) {
				refRelPath := extractRelativeSchemaPath(refURL)
				c.mu.RLock()
				data, ok := c.rawSchemas[refRelPath]
				c.mu.RUnlock()
				if ok {
					log.Debugf(ctx, "$ref from memory: %s -> %s", refURL.String(), refRelPath)
					return data, nil
				}
				log.Debugf(ctx, "$ref not in memory, fetching from network: %s", refURL.String())
				return freshReadFromURI(l, refURL)
			}

			doc, err = loader.LoadFromData(schemaBytes)
			if err != nil {
				log.Errorf(ctx, err, "Failed to load schema from memory: %s", schemaPath)
				return nil, fmt.Errorf("failed to load schema from %s: %w", schemaPath, err)
			}
			if err := doc.Validate(ctx); err != nil {
				log.Debugf(ctx, "Schema validation warnings for %s: %v", schemaPath, err)
			}
			c.set(urlHash, doc, ttl)
			log.Debugf(ctx, "Loaded and cached schema from memory: %s", schemaPath)
			return doc, nil
		}
	}

	// Step 2: LRU schemaCache — previously parsed docs.
	if doc, found := c.get(urlHash); found {
		log.Debugf(ctx, "Schema LRU cache hit for: %s", schemaPath)
		return doc, nil
	}

	// Step 3: Network — fetch from @context URL.
	log.Debugf(ctx, "Schema not in memory or cache, fetching from network: %s", schemaPath)
	if !isValidSchemaPath(schemaPath) {
		return nil, fmt.Errorf("invalid schema path: %s", schemaPath)
	}
	if u.Scheme == "http" || u.Scheme == "https" {
		loadCtx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()
		loader.Context = loadCtx
		doc, err = loader.LoadFromURI(u)
	} else {
		filePath := schemaPath
		if u.Scheme == "file" {
			filePath = u.Path
		}
		doc, err = loader.LoadFromFile(filePath)
	}

	if err != nil {
		log.Errorf(ctx, err, "Failed to load schema from: %s", schemaPath)
		return nil, fmt.Errorf("failed to load schema from %s: %w", schemaPath, err)
	}

	// Validate loaded schema (non-blocking, just log warnings)
	if err := doc.Validate(ctx); err != nil {
		log.Debugf(ctx, "Schema validation warnings for %s: %v", schemaPath, err)
	}

	c.set(urlHash, doc, ttl)
	log.Debugf(ctx, "Loaded and cached schema from: %s", schemaPath)

	return doc, nil
}

// findReferencedObjects recursively finds domain-specific objects with @context.
func findReferencedObjects(data interface{}, path string) []referencedObject {
	var results []referencedObject

	switch v := data.(type) {
	case map[string]interface{}:
		// Check for @context and @type
		if contextVal, hasContext := v["@context"].(string); hasContext {
			if typeVal, hasType := v["@type"].(string); hasType {
				results = append(results, referencedObject{
					Path:    path,
					Context: contextVal,
					Type:    typeVal,
					Data:    v,
				})
			}
		}

		// Recurse into nested objects
		for key, val := range v {
			newPath := key
			if path != "" {
				newPath = path + "." + key
			}
			results = append(results, findReferencedObjects(val, newPath)...)
		}

	case []interface{}:
		// Recurse into arrays
		for i, item := range v {
			newPath := fmt.Sprintf("%s[%d]", path, i)
			results = append(results, findReferencedObjects(item, newPath)...)
		}
	}

	return results
}

// transformContextToSchemaURL transforms @context URL to schema URL.
func transformContextToSchemaURL(contextURL string) string {
	// transformation: context.jsonld -> attributes.yaml
	return strings.Replace(contextURL, "context.jsonld", "attributes.yaml", 1)
}

// findSchemaByType finds a schema in the document by @type value.
func findSchemaByType(ctx context.Context, doc *openapi3.T, typeName string) (*openapi3.SchemaRef, error) {
	if doc.Components == nil || doc.Components.Schemas == nil {
		return nil, fmt.Errorf("no schemas found in document")
	}

	// Try direct match by schema name
	if schema, exists := doc.Components.Schemas[typeName]; exists {
		log.Debugf(ctx, "Found schema by direct match: %s", typeName)
		return schema, nil
	}

	// Fallback: Try x-jsonld.@type match
	for name, schema := range doc.Components.Schemas {
		if schema.Value == nil {
			continue
		}
		if xJsonld, ok := schema.Value.Extensions["x-jsonld"].(map[string]interface{}); ok {
			if atType, ok := xJsonld["@type"].(string); ok && atType == typeName {
				log.Debugf(ctx, "Found schema by x-jsonld.@type match: %s (mapped to %s)", typeName, name)
				return schema, nil
			}
		}
	}

	return nil, fmt.Errorf("no schema found for @type: %s", typeName)
}

// isAllowedDomain checks if the host of an already-parsed URL is in the allowlist.
// An empty allowlist returns true (no restriction configured).
func isAllowedDomain(u *url.URL, allowedDomains []string) bool {
	if len(allowedDomains) == 0 {
		return true
	}
	for _, domain := range allowedDomains {
		domain = strings.TrimSpace(domain)
		if domain == "" {
			continue
		}
		if u.Host == domain || strings.HasSuffix(u.Host, "."+domain) {
			return true
		}
	}
	return false
}

// validateReferencedObject validates a single object with @context.
func (c *schemaCache) validateReferencedObject(
	ctx context.Context,
	obj referencedObject,
	ttl, timeout time.Duration,
	allowedDomains []string,
	localSchema bool,
) error {
	var doc *openapi3.T

	if localSchema {
		typeName := obj.Type
		if idx := strings.LastIndex(typeName, ":"); idx >= 0 {
			typeName = typeName[idx+1:]
		}
		if typeName != "" && !strings.ContainsAny(typeName, "/\\") {
			if localDoc, localErr := c.loadSchemaFromPath(ctx, typeName+"/attributes.yaml", ttl, timeout, localSchema); localErr != nil {
				log.Debugf(ctx, "local @type lookup failed for %s: %v", obj.Type, localErr)
			} else {
				doc = localDoc
			}
		}
	}

	if doc == nil {
		if len(allowedDomains) > 0 {
			// Allowlist is configured → restrict to http/https only and check host.
			// Parsing once covers both the scheme check and the domain check.
			u, err := url.Parse(obj.Context)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
				log.Warnf(ctx, "Invalid or disallowed scheme in @context: %s", obj.Context)
				return model.NewCodedError("SCH_INVALID_JSONLD_CONTEXT", fmt.Sprintf("invalid scheme in @context: %s", obj.Context))
			}
			if !isAllowedDomain(u, allowedDomains) {
				log.Warnf(ctx, "Domain not in whitelist: %s", obj.Context)
				return model.NewCodedError("SCH_INVALID_JSONLD_CONTEXT", fmt.Sprintf("domain not allowed: %s", obj.Context))
			}
		}
		schemaPath := transformContextToSchemaURL(obj.Context)
		log.Debugf(ctx, "Transformed %s -> %s (localSchema=%v)", obj.Context, schemaPath, localSchema)
		var err error
		doc, err = c.loadSchemaFromPath(ctx, schemaPath, ttl, timeout, false)
		if err != nil {
			return model.NewCodedErrorWithCause("SCH_SCHEMA_ADAPTATION_FAILED", err.Error(), obj.Path, err)
		}
	}

	// Find schema by @type
	schema, err := findSchemaByType(ctx, doc, obj.Type)
	if err != nil {
		log.Errorf(ctx, err, "Schema not found for @type: %s at path: %s", obj.Type, obj.Path)
		return model.NewCodedErrorWithCause("SCH_INVALID_ENTITY_TYPE", err.Error(), obj.Path, err)
	}

	// Strip JSON-LD metadata before validation
	domainData := make(map[string]interface{}, len(obj.Data)-2)
	for k, v := range obj.Data {
		if k != "@context" && k != "@type" {
			domainData[k] = v
		}
	}

	// Validate domain-specific data against schema
	opts := []openapi3.SchemaValidationOption{
		openapi3.VisitAsRequest(),
		openapi3.EnableFormatValidation(),
	}
	if err := schema.Value.VisitJSON(domainData, opts...); err != nil {
		// Stripping is for schemas that do not mention the JSON-LD keys (often
		// with additionalProperties: false). A schema that declares or requires
		// @context or @type (directly, through allOf, or in a oneOf/anyOf branch)
		// can never pass without them, so validate the object as it was sent.
		if !declaresJSONLDKeys(schema.Value) {
			log.Debugf(ctx, "Validation failed for @type: %s at path: %s: %v", obj.Type, obj.Path, err)
			return err
		}
		if errAsSent := schema.Value.VisitJSON(obj.Data, opts...); errAsSent != nil {
			log.Debugf(ctx, "Validation failed for @type: %s at path: %s: %v", obj.Type, obj.Path, errAsSent)
			return errAsSent
		}
	}

	log.Debugf(ctx, "Validation passed for @type: %s at path: %s", obj.Type, obj.Path)
	return nil
}

// declaresJSONLDKeys reports whether the schema lists @context or @type in its
// properties or required, following allOf, oneOf and anyOf.
func declaresJSONLDKeys(s *openapi3.Schema) bool {
	return declaresJSONLDKeysSeen(s, map[*openapi3.Schema]bool{})
}

func declaresJSONLDKeysSeen(s *openapi3.Schema, seen map[*openapi3.Schema]bool) bool {
	if s == nil || seen[s] {
		return false
	}
	seen[s] = true
	for _, k := range []string{"@context", "@type"} {
		if _, ok := s.Properties[k]; ok {
			return true
		}
	}
	for _, r := range s.Required {
		if r == "@context" || r == "@type" {
			return true
		}
	}
	for _, refs := range []openapi3.SchemaRefs{s.AllOf, s.OneOf, s.AnyOf} {
		for _, r := range refs {
			if r != nil && declaresJSONLDKeysSeen(r.Value, seen) {
				return true
			}
		}
	}
	return false
}
