package telemetry

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http"
	"strings"
	"time"

	logger "github.com/beckn-one/beckn-onix/pkg/log"
	"github.com/beckn-one/beckn-onix/pkg/model"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/log"
	"go.opentelemetry.io/otel/log/global"
)

const auditLoggerName = "Beckn_ONIX"

func EmitAuditLogs(ctx context.Context, body []byte, header http.Header, attrs ...attribute.KeyValue) {
	// global.GetLoggerProvider() always returns a no-op provider (never nil),
	// so a nil-check on the provider is ineffective. Instead we rely on the
	// logEnabled atomic flag, which otelsetup sets to true after calling
	// global.SetLoggerProvider with a real SDK provider. Observability is
	// optional, so a disabled logs path is expected in production — emit a
	// debug breadcrumb rather than a warning to avoid per-request WARN noise.
	if !LogsEnabled() {
		logger.Debugf(ctx, "audit logs disabled, skipping emit")
		return
	}

	provider := global.GetLoggerProvider()

	sum := sha256.Sum256(body)
	auditBody := ProcessAuditPayload(ctx, body)
	auditlog := provider.Logger(auditLoggerName)
	record := log.Record{}
	record.SetBody(attribute.StringValue(validUTF8(string(auditBody))))
	record.SetTimestamp(time.Now())
	record.SetObservedTimestamp(time.Now())
	record.SetSeverity(log.SeverityInfo)

	checkSum := hex.EncodeToString(sum[:])

	txnID, _ := ctx.Value(model.ContextKeyTxnID).(string)
	msgID, _ := ctx.Value(model.ContextKeyMsgID).(string)
	parentID, _ := ctx.Value(model.ContextKeyParentID).(string)

	record.AddAttributes(
		attribute.String("checkSum", checkSum),
		attribute.String("log_uuid", uuid.New().String()),
		attribute.String("transaction_id", txnID),
		attribute.String("message_id", msgID),
		attribute.String("parent_id", parentID),
	)

	for _, kv := range attrs {
		if kv.Value.Type() == attribute.STRING {
			kv.Value = attribute.StringValue(validUTF8(kv.Value.AsString()))
		}
		record.AddAttributes(kv)
	}

	// cfg was already read above via ProcessAuditPayload → GetCompiledConfig, but we
	// re-read here to avoid threading the value through. The RWMutex is uncontended
	// on the read path so the cost is negligible; if that changes, snapshot once at
	// the top of this function instead.
	if cfg := GetCompiledConfig(); cfg != nil && cfg.CaptureSignatureHeaders() && header != nil {
		for _, name := range signatureHeaders {
			if val := header.Get(name); val != "" {
				// strings.ToLower is intentional: OTel semantic conventions require
				// header attribute keys to be lowercase (e.g. "x-request-id").
				// header.Get uses canonical MIME casing internally, so lookup is
				// case-insensitive regardless of how name is cased in signatureHeaders.
				record.AddAttributes(attribute.String("http.request.header."+strings.ToLower(name), validUTF8(val)))
			}
		}
	}

	auditlog.Emit(ctx, record)
}

// validUTF8 replaces the bytes of s that are not valid UTF-8 with U+FFFD. A
// single invalid string field makes the OTLP export of the whole batch fail,
// which also loses the other audit records in it. The checkSum attribute is
// still computed over the original body.
func validUTF8(s string) string {
	return strings.ToValidUTF8(s, "\uFFFD")
}
