package feishu

import (
	"context"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
)

type permissionAuthClient interface {
	Auth(context.Context, *larkdrive.AuthPermissionMemberReq, ...larkcore.RequestOptionFunc) (*larkdrive.AuthPermissionMemberResp, error)
}

func decorateDocumentOutcome(outcome domain.DocumentOutcome, retention ownerRetentionResult) domain.DocumentOutcome {
	outcome.AppEditRetained = retention.EditRetained
	outcome.AppShareRetained = retention.ShareRetained
	outcome.PermissionCheckOutcome = retention.PermissionCheckOutcome
	return outcome
}

type retainingOwnerTransferer interface {
	ownerTransferer
	HasPermission(context.Context, string, string) (bool, error)
}

type ownerRetentionResult struct {
	Transferred            bool
	Outcome                string
	EditRetained           bool
	ShareRetained          bool
	PermissionCheckOutcome string
}

func (t larkOwnerTransferer) HasPermission(ctx context.Context, documentID, action string) (bool, error) {
	client, ok := t.client.(permissionAuthClient)
	if !ok || documentID == "" {
		return false, nil
	}
	response, err := client.Auth(ctx, larkdrive.NewAuthPermissionMemberReqBuilder().Token(documentID).Type(larkdrive.TokenTypeDocx).Action(action).Build())
	if err != nil || response == nil || !response.Success() || response.Data == nil || response.Data.AuthResult == nil {
		return false, err
	}
	return *response.Data.AuthResult, nil
}

func transferDocumentOwnerRetainingAccess(ctx context.Context, client retainingOwnerTransferer, documentID, ownerOpenID string) ownerRetentionResult {
	result := ownerRetentionResult{Outcome: "not_attempted", PermissionCheckOutcome: "not_checked"}
	if client == nil || documentID == "" || ownerOpenID == "" {
		return result
	}
	editBefore, editErr := client.HasPermission(ctx, documentID, larkdrive.PermEdit)
	shareBefore, shareErr := client.HasPermission(ctx, documentID, larkdrive.PermShare)
	if editErr != nil || shareErr != nil || !editBefore || !shareBefore {
		result.Outcome = "preflight_failed"
		result.PermissionCheckOutcome = "failed"
		return result
	}
	result.Transferred, result.Outcome = client.TransferOwner(ctx, documentID, ownerOpenID)
	if !result.Transferred {
		return result
	}
	result.EditRetained, editErr = client.HasPermission(ctx, documentID, larkdrive.PermEdit)
	result.ShareRetained, shareErr = client.HasPermission(ctx, documentID, larkdrive.PermShare)
	if editErr != nil || shareErr != nil || !result.EditRetained || !result.ShareRetained {
		result.Outcome = "retention_breach"
		result.PermissionCheckOutcome = "failed"
		return result
	}
	result.PermissionCheckOutcome = "verified"
	return result
}
