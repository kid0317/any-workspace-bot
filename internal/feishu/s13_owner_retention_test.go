package feishu

import (
	"context"
	"reflect"
	"testing"

	larkcore "github.com/larksuite/oapi-sdk-go/v3/core"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
)

type capturingOwnerTransferClient struct {
	request *larkdrive.TransferOwnerPermissionMemberReq
}

type fakeRetainingOwnerTransferer struct {
	authResults map[string][]bool
	transfers   int
}

func (f *fakeRetainingOwnerTransferer) TransferOwner(context.Context, string, string) (bool, string) {
	f.transfers++
	return true, "transferred"
}

func (f *fakeRetainingOwnerTransferer) HasPermission(_ context.Context, _ string, action string) (bool, error) {
	values := f.authResults[action]
	if len(values) == 0 {
		return false, nil
	}
	f.authResults[action] = values[1:]
	return values[0], nil
}

func (c *capturingOwnerTransferClient) TransferOwner(_ context.Context, request *larkdrive.TransferOwnerPermissionMemberReq, _ ...larkcore.RequestOptionFunc) (*larkdrive.TransferOwnerPermissionMemberResp, error) {
	c.request = request
	return &larkdrive.TransferOwnerPermissionMemberResp{CodeError: larkcore.CodeError{Code: 0}}, nil
}

func TestS13OwnerTransferRetainsAppFullAccess(t *testing.T) {
	client := &capturingOwnerTransferClient{}
	transferred, outcome := larkOwnerTransferer{client: client}.TransferOwner(context.Background(), "docx-token", "ou-sender")
	if !transferred || outcome != "transferred" || client.request == nil {
		t.Fatalf("transferred=%t outcome=%q request=%#v", transferred, outcome, client.request)
	}
	query := ownerTransferQuery(t, client.request)
	if got := query["remove_old_owner"]; !reflect.DeepEqual(got, []string{"false"}) {
		t.Fatalf("remove_old_owner=%v, want false", got)
	}
	if got := query["old_owner_perm"]; !reflect.DeepEqual(got, []string{"full_access"}) {
		t.Fatalf("old_owner_perm=%v, want full_access", got)
	}
}

func TestS13OwnerTransferChecksEditAndShareBeforeAndAfter(t *testing.T) {
	client := &fakeRetainingOwnerTransferer{authResults: map[string][]bool{"edit": {true, true}, "share": {true, true}}}
	result := transferDocumentOwnerRetainingAccess(context.Background(), client, "docx-token", "ou-sender")
	if !result.Transferred || result.Outcome != "transferred" || !result.EditRetained || !result.ShareRetained || result.PermissionCheckOutcome != "verified" || client.transfers != 1 {
		t.Fatalf("result=%#v transfers=%d", result, client.transfers)
	}
}

func TestS13OwnerTransferFailsClosedBeforeTransferAndDetectsRetentionBreach(t *testing.T) {
	preflight := &fakeRetainingOwnerTransferer{authResults: map[string][]bool{"edit": {true}, "share": {false}}}
	result := transferDocumentOwnerRetainingAccess(context.Background(), preflight, "docx-token", "ou-sender")
	if result.Transferred || result.Outcome != "preflight_failed" || preflight.transfers != 0 {
		t.Fatalf("preflight result=%#v transfers=%d", result, preflight.transfers)
	}
	postflight := &fakeRetainingOwnerTransferer{authResults: map[string][]bool{"edit": {true, true}, "share": {true, false}}}
	result = transferDocumentOwnerRetainingAccess(context.Background(), postflight, "docx-token", "ou-sender")
	if !result.Transferred || result.Outcome != "retention_breach" || !result.EditRetained || result.ShareRetained || result.PermissionCheckOutcome != "failed" || postflight.transfers != 1 {
		t.Fatalf("postflight result=%#v transfers=%d", result, postflight.transfers)
	}
}

func ownerTransferQuery(t *testing.T, request *larkdrive.TransferOwnerPermissionMemberReq) map[string][]string {
	t.Helper()
	value := reflect.ValueOf(request).Elem().FieldByName("apiReq")
	if value.IsNil() {
		t.Fatal("transfer request apiReq is nil")
	}
	query := value.Elem().FieldByName("QueryParams")
	result := make(map[string][]string, query.Len())
	iterator := query.MapRange()
	for iterator.Next() {
		key := iterator.Key().String()
		values := iterator.Value()
		items := make([]string, values.Len())
		for index := range items {
			items[index] = values.Index(index).String()
		}
		result[key] = items
	}
	return result
}
