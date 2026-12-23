package gameplay_test

import (
	"context"

	"github.com/woogles-io/liwords/pkg/entity"
	"github.com/woogles-io/liwords/pkg/stores"
)

// The golden test's store call. The code that wrote the golden file made it
// with SetRatings, gone since.

func seedRatings(ctx context.Context, st *stores.Stores, p0, p1 string, variant entity.VariantKey,
	r0, r1 *entity.SingleRating) error {
	return st.UserStore.UpdateRatings(ctx, p0, p1, variant, nil,
		func(_, _ *entity.SingleRating) (entity.RatedGame, error) {
			return entity.RatedGame{After: [2]*entity.SingleRating{r0, r1}}, nil
		})
}
