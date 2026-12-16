package feishu

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"sort"
	"time"

	"github.com/kid0317/any-workspace-bot/internal/domain"
	"github.com/kid0317/any-workspace-bot/internal/toolcatalog"
	larkdrive "github.com/larksuite/oapi-sdk-go/v3/service/drive/v1"
)

type s13PermissionArguments struct {
	DocumentURL string                       `json:"document_url"`
	PageToken   string                       `json:"page_token,omitempty"`
	PageSize    int                          `json:"page_size,omitempty"`
	Perm        string                       `json:"perm,omitempty"`
	Target      struct{ Kind, Value string } `json:"target,omitempty"`
}

type s13Collaborator struct {
	Target       map[string]string `json:"target"`
	MemberID     string            `json:"member_id"`
	Perm         string            `json:"perm"`
	Name         string            `json:"name,omitempty"`
	IsOwner      bool              `json:"is_owner"`
	IsCurrentApp bool              `json:"is_current_app"`
	Modifiable   bool              `json:"modifiable"`
}

func (s *API) s13PermissionAction(ctx context.Context, request domain.DocumentActionRequest) (json.RawMessage, error) {
	var arguments s13PermissionArguments
	if json.Unmarshal(request.Arguments, &arguments) != nil {
		return nil, fmt.Errorf("permission parameters are invalid")
	}
	switch request.Tool {
	case toolcatalog.FeishuToolDocPermissionsGet:
		if request.DocumentID == "" {
			return nil, fmt.Errorf("document id is invalid")
		}
		auth := map[string]bool{}
		for _, action := range []string{larkdrive.PermView, larkdrive.PermEdit, larkdrive.PermShare} {
			allowed, err := s.s13PermissionAuth(ctx, request.DocumentID, action)
			if err != nil {
				return nil, err
			}
			auth[action] = allowed
		}
		public, err := s.s13PublicAccess(ctx, request.DocumentID)
		if err != nil {
			return nil, err
		}
		members, err := s.s13Members(ctx, request.DocumentID)
		if err != nil {
			return nil, err
		}
		revision, err := s.s13CurrentRevision(ctx, request.DocumentID)
		if err != nil {
			return nil, err
		}
		var owner any
		for _, member := range members {
			if member.IsOwner {
				owner = member
				break
			}
		}
		return s13JSON(map[string]any{"auth": auth, "owner": owner, "public_setting": public, "collaborator_count": len(members), "revision_id": revision})
	case toolcatalog.FeishuToolDocCollaboratorsList:
		members, err := s.s13Members(ctx, request.DocumentID)
		if err != nil {
			return nil, err
		}
		pageSize := arguments.PageSize
		if pageSize == 0 {
			pageSize = 50
		}
		if pageSize < 1 || pageSize > 100 {
			return nil, fmt.Errorf("collaborator page size is invalid")
		}
		offset, digest, err := s13DecodeMemberPage(arguments.PageToken)
		if err != nil {
			return nil, err
		}
		currentDigest := s13MemberDigest(members)
		if arguments.PageToken != "" && digest != currentDigest {
			return nil, fmt.Errorf("page_stale: collaborator list changed")
		}
		if offset < 0 || offset > len(members) {
			return nil, fmt.Errorf("collaborator page token is invalid")
		}
		end := offset + pageSize
		if end > len(members) {
			end = len(members)
		}
		result := map[string]any{"collaborators": members[offset:end]}
		if end < len(members) {
			token := s13EncodeMemberPage(end, currentDigest)
			result["next_action"] = map[string]any{"tool": request.Tool, "arguments": map[string]any{"document_url": arguments.DocumentURL, "page_token": token, "page_size": pageSize}}
		}
		return s13JSON(result)
	case toolcatalog.FeishuToolDocCollaboratorAdd, toolcatalog.FeishuToolDocCollaboratorUpdate, toolcatalog.FeishuToolDocCollaboratorRemove:
		return s.s13CollaboratorMutation(ctx, request, arguments)
	default:
		return nil, fmt.Errorf("permission action is invalid")
	}
}

func (s *API) s13PermissionAuth(ctx context.Context, documentID, action string) (bool, error) {
	response, err := s.drive.PermissionMember.Auth(ctx, larkdrive.NewAuthPermissionMemberReqBuilder().Token(documentID).Type(larkdrive.TokenTypeDocx).Action(action).Build())
	if err != nil {
		return false, fmt.Errorf("check %s permission: %w", action, err)
	}
	if response == nil || !response.Success() || response.Data == nil || response.Data.AuthResult == nil {
		return false, s13ResponseError("check permission", response)
	}
	return *response.Data.AuthResult, nil
}

func (s *API) s13Members(ctx context.Context, documentID string) ([]s13Collaborator, error) {
	response, err := s.drive.PermissionMember.List(ctx, larkdrive.NewListPermissionMemberReqBuilder().Token(documentID).Type(larkdrive.TokenTypeListPermissionMemberDocx).PermType(larkdrive.PermTypeListPermissionMemberContainer).Build())
	if err != nil {
		return nil, fmt.Errorf("list collaborators: %w", err)
	}
	if response == nil || !response.Success() || response.Data == nil {
		return nil, s13ResponseError("list collaborators", response)
	}
	items := make([]s13Collaborator, 0, len(response.Data.Items))
	for _, member := range response.Data.Items {
		if member == nil || member.MemberType == nil || member.MemberId == nil || member.Perm == nil {
			continue
		}
		kind := s13ExternalMemberKind(*member.MemberType)
		target := map[string]string{"kind": kind, "value": *member.MemberId}
		isApp := kind == "app_id" && *member.MemberId == s.config.AppId
		isOwner := member.Type != nil && (*member.Type == "owner" || *member.Type == "document_owner")
		name := ""
		if member.Name != nil {
			name = *member.Name
		}
		items = append(items, s13Collaborator{Target: target, MemberID: *member.MemberId, Perm: *member.Perm, Name: name, IsOwner: isOwner, IsCurrentApp: isApp, Modifiable: !isOwner && !isApp && kind != ""})
	}
	sort.Slice(items, func(i, j int) bool {
		return items[i].Target["kind"]+items[i].MemberID < items[j].Target["kind"]+items[j].MemberID
	})
	return items, nil
}

func (s *API) s13CollaboratorMutation(ctx context.Context, request domain.DocumentActionRequest, arguments s13PermissionArguments) (json.RawMessage, error) {
	memberType, memberID, memberKind, err := s.s13ResolveCollaboratorTarget(request, arguments.Target.Kind, arguments.Target.Value)
	if err != nil {
		return nil, err
	}
	if memberKind == "app_id" && memberID == s.config.AppId {
		return nil, fmt.Errorf("current App collaborator cannot be modified: %w", domain.ErrDocumentRejected)
	}
	members, err := s.s13Members(ctx, request.DocumentID)
	if err != nil {
		return nil, err
	}
	var before *s13Collaborator
	for index := range members {
		if members[index].MemberID == memberID && members[index].Target["kind"] == memberKind {
			before = &members[index]
			break
		}
	}
	if before != nil && (before.IsOwner || before.IsCurrentApp || !before.Modifiable) {
		return nil, fmt.Errorf("owner or protected collaborator cannot be modified: %w", domain.ErrDocumentRejected)
	}
	if request.Apply {
		if err := s13VerifyExpectedBefore(request.ExpectedBefore, before); err != nil {
			return nil, err
		}
	}
	after := map[string]any{"target": map[string]string{"kind": memberKind, "value": memberID}}
	if request.Tool != toolcatalog.FeishuToolDocCollaboratorRemove {
		if arguments.Perm != "view" && arguments.Perm != "edit" && arguments.Perm != "full_access" {
			return nil, fmt.Errorf("collaborator permission is invalid")
		}
		after["perm"] = arguments.Perm
	}
	if request.Preview {
		return s13JSON(map[string]any{"before": before, "after": after})
	}
	if !request.Apply {
		return nil, fmt.Errorf("collaborator mutation requires preview and apply")
	}
	memberTypeName := s13MemberResourceType(memberKind)
	switch request.Tool {
	case toolcatalog.FeishuToolDocCollaboratorAdd:
		if before != nil {
			return nil, fmt.Errorf("collaborator already exists: %w", domain.ErrDocumentRejected)
		}
		base := larkdrive.NewBaseMemberBuilder().MemberType(memberType).MemberId(memberID).Perm(arguments.Perm).PermType(larkdrive.PermTypeContainer).Type(memberTypeName).Build()
		startedAt := time.Now()
		response, err := s.drive.PermissionMember.Create(ctx, larkdrive.NewCreatePermissionMemberReqBuilder().Token(request.DocumentID).Type(larkdrive.TokenTypeV2CreatePermissionMemberDocx).NeedNotification(false).BaseMember(base).Build())
		if response != nil {
			s.logFeishuAPICall("drive.permission_member.create", startedAt, &response.CodeError, err)
		} else {
			s.logFeishuAPICall("drive.permission_member.create", startedAt, nil, err)
		}
		if err != nil {
			return nil, fmt.Errorf("add collaborator: %w", err)
		}
		if response == nil {
			return nil, s13ResponseError("add collaborator", response)
		}
		if !response.Success() {
			return nil, fmt.Errorf("add collaborator: %w code=%d", domain.ErrDocumentRejected, response.Code)
		}
	case toolcatalog.FeishuToolDocCollaboratorUpdate:
		if before == nil {
			return nil, fmt.Errorf("collaborator does not exist: %w", domain.ErrDocumentRejected)
		}
		base := larkdrive.NewBaseMemberBuilder().MemberType(memberType).MemberId(memberID).Perm(arguments.Perm).PermType(larkdrive.PermTypeContainer).Type(memberTypeName).Build()
		startedAt := time.Now()
		response, err := s.drive.PermissionMember.Update(ctx, larkdrive.NewUpdatePermissionMemberReqBuilder().Token(request.DocumentID).Type(larkdrive.TokenTypeUpdatePermissionMemberDocx).MemberId(memberID).NeedNotification(false).BaseMember(base).Build())
		if response != nil {
			s.logFeishuAPICall("drive.permission_member.update", startedAt, &response.CodeError, err)
		} else {
			s.logFeishuAPICall("drive.permission_member.update", startedAt, nil, err)
		}
		if err != nil {
			return nil, fmt.Errorf("update collaborator: %w", err)
		}
		if response == nil {
			return nil, s13ResponseError("update collaborator", response)
		}
		if !response.Success() {
			return nil, fmt.Errorf("update collaborator: %w code=%d", domain.ErrDocumentRejected, response.Code)
		}
	case toolcatalog.FeishuToolDocCollaboratorRemove:
		if before == nil {
			return nil, fmt.Errorf("collaborator does not exist: %w", domain.ErrDocumentRejected)
		}
		body := larkdrive.NewDeletePermissionMemberReqBodyBuilder().Type(memberTypeName).PermType(larkdrive.PermTypeDeletePermissionMemberContainer).Build()
		startedAt := time.Now()
		response, err := s.drive.PermissionMember.Delete(ctx, larkdrive.NewDeletePermissionMemberReqBuilder().Token(request.DocumentID).Type(larkdrive.TokenTypeV2DeletePermissionMemberDocx).MemberType(memberType).MemberId(memberID).Body(body).Build())
		if response != nil {
			s.logFeishuAPICall("drive.permission_member.delete", startedAt, &response.CodeError, err)
		} else {
			s.logFeishuAPICall("drive.permission_member.delete", startedAt, nil, err)
		}
		if err != nil {
			return nil, fmt.Errorf("remove collaborator: %w", err)
		}
		if response == nil {
			return nil, s13ResponseError("remove collaborator", response)
		}
		if !response.Success() {
			return nil, fmt.Errorf("remove collaborator: %w code=%d", domain.ErrDocumentRejected, response.Code)
		}
	}
	readBack, err := s.s13Members(ctx, request.DocumentID)
	if err != nil {
		return nil, err
	}
	var found *s13Collaborator
	for index := range readBack {
		if readBack[index].MemberID == memberID && readBack[index].Target["kind"] == memberKind {
			found = &readBack[index]
			break
		}
	}
	if request.Tool == toolcatalog.FeishuToolDocCollaboratorRemove && found != nil {
		return nil, fmt.Errorf("collaborator removal read-back mismatch")
	}
	if request.Tool != toolcatalog.FeishuToolDocCollaboratorRemove && (found == nil || found.Perm != arguments.Perm) {
		return nil, fmt.Errorf("collaborator read-back mismatch")
	}
	return s13JSON(map[string]any{"before": before, "collaborator": found, "removed_member": map[string]string{"kind": memberKind, "value": memberID}, "read_back": true})
}

func (s *API) s13ResolveCollaboratorTarget(request domain.DocumentActionRequest, kind, value string) (string, string, string, error) {
	switch kind {
	case "current_sender":
		kind, value = "open_id", request.ActorOpenID
	case "current_chat":
		if request.Reply.Type != "chat_id" {
			return "", "", "", fmt.Errorf("current chat target is unavailable")
		}
		kind, value = "open_chat_id", request.Reply.ID
	}
	if value == "" {
		return "", "", "", fmt.Errorf("collaborator target is invalid")
	}
	mapping := map[string]string{"email": "email", "open_id": "openid", "user_id": "userid", "union_id": "unionid", "open_chat_id": "openchat", "group_id": "groupid", "app_id": "appid"}
	memberType := mapping[kind]
	if memberType == "" {
		return "", "", "", fmt.Errorf("collaborator target kind is invalid")
	}
	return memberType, value, kind, nil
}

func s13ExternalMemberKind(memberType string) string {
	return map[string]string{"email": "email", "openid": "open_id", "userid": "user_id", "unionid": "union_id", "openchat": "open_chat_id", "groupid": "group_id", "appid": "app_id"}[memberType]
}
func s13MemberResourceType(kind string) string {
	if kind == "open_chat_id" {
		return "chat"
	}
	if kind == "group_id" {
		return "group"
	}
	if kind == "app_id" {
		return "appid"
	}
	return "user"
}
func s13MemberDigest(items []s13Collaborator) string {
	encoded, _ := json.Marshal(items)
	return fmt.Sprintf("%x", sha256.Sum256(encoded))
}
func s13EncodeMemberPage(offset int, digest string) string {
	encoded, _ := json.Marshal(map[string]any{"offset": offset, "digest": digest})
	return base64.RawURLEncoding.EncodeToString(encoded)
}
func s13DecodeMemberPage(token string) (int, string, error) {
	if token == "" {
		return 0, "", nil
	}
	encoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return 0, "", fmt.Errorf("collaborator page token is invalid")
	}
	var value struct {
		Offset int    `json:"offset"`
		Digest string `json:"digest"`
	}
	if json.Unmarshal(encoded, &value) != nil || value.Offset < 0 || value.Digest == "" {
		return 0, "", fmt.Errorf("collaborator page token is invalid")
	}
	return value.Offset, value.Digest, nil
}
