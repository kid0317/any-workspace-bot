package attachment

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/kid0317/any-workspace-bot/internal/domain"
)

func TestReferencesAreFetchedAtPreparationAndFailureRemainsVisible(t *testing.T) {
	for _, unavailable := range []bool{false, true} {
		s := Service{ReferenceReader: func(_ context.Context, _ domain.App, id string) ([]string, error) {
			if id != "om_parent" {
				t.Fatal("wrong reference")
			}
			if unavailable {
				return nil, errors.New("permission_denied")
			}
			return []string{"parent hidden word", "second forwarded message"}, nil
		}}
		in := domain.Input{Parts: []domain.InputPart{{Type: "reference", MessageID: "om_parent"}, {Type: "text", Text: "question"}}}
		got, err := s.Prepare(context.Background(), domain.App{}, in)
		if err != nil || len(got.Content) != 2 || got.Content[1].Text != "question" {
			t.Fatalf("reference preparation: %+v %v", got, err)
		}
		if unavailable != strings.Contains(got.Content[0].Text, "unavailable") || (!unavailable && !strings.Contains(got.Content[0].Text, "second forwarded message")) {
			t.Fatal("reference unavailable/content not explicit")
		}
	}
}
