package domain

import (
	"context"
	"encoding/json"
	"errors"
	"os"
)

// ErrDocumentRejected marks an authoritative nonzero API response, rather than
// an external write whose network outcome is unknown.
var ErrDocumentRejected = errors.New("document_api_rejected")

type ReplyTarget struct{ ID, Type string }

// DocumentOutcome describes the visible state of a document action without
// exposing any credential or routing information.
type DocumentOutcome struct {
	DocumentID           string
	URLResolutionOutcome string
	URL                  string
	ContentWritten       bool
	AnnouncementOutcome  string
	// OwnerTransferred is true only when Feishu explicitly confirms that the
	// ingress actor became the owner of this newly-created document.
	OwnerTransferred     bool
	OwnerTransferOutcome string
	// Retention records proof that the App kept the permissions needed for
	// later block edits, media insertion, and permission management.
	AppEditRetained        bool
	AppShareRetained       bool
	PermissionCheckOutcome string
}

// DocumentActionRequest is executed by the App's authenticated Feishu API.
// Local media is opened
// once by feishuaction and passed as an fd so the adapter never re-resolves a
// caller-controlled path.
type DocumentActionRequest struct {
	Tool         string
	DocumentID   string
	Arguments    json.RawMessage
	ActorOpenID  string
	ChannelKey   string
	WorkspaceDir string
	Reply        ReplyTarget
	File         *os.File
	FileName     string
	FileSize     int64
	// ExpectedBefore is the authenticated preview response for a high-risk
	// apply. Adapters compare its before state with a fresh read before writing.
	ExpectedBefore json.RawMessage
	Preview        bool
	Apply          bool
}

type DocumentActionClient interface {
	ExecuteDocumentAction(context.Context, DocumentActionRequest) (json.RawMessage, error)
}
