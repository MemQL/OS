package generate

import (
	"math"
	"math/rand/v2"

	"github.com/MemQL/OS/interface/screen"
)

// More returns up to n versions of the shape that the screen does not have
// and that were not disliked, each as far as it can be from the ones the
// screen has and the ones taken before it. The candidates are the space
// without the ids of have and disliked, shuffled by the seed. Each take is the
// candidate whose smallest distance to have and to what is already taken is
// largest; a tie goes to the earlier candidate. It returns fewer than n when
// the candidates run out. The same call always gives the same versions.
func More(s screen.Shape, have []screen.Arrangement, disliked []string, seed uint64, n int) []Made {
	if n <= 0 {
		return nil
	}
	skip := map[string]bool{}
	haveNormal := make([]screen.Arrangement, len(have))
	for i, a := range have {
		haveNormal[i] = screen.Normalize(a, s)
		skip[haveNormal[i].ID()] = true
	}
	for _, id := range disliked {
		skip[id] = true
	}

	sp := spaceOf(s)
	var candidates []int // indexes into sp
	for i, id := range sp.ids {
		if !skip[id] {
			candidates = append(candidates, i)
		}
	}
	r := rand.New(rand.NewPCG(seed, 0))
	r.Shuffle(len(candidates), func(i, j int) {
		candidates[i], candidates[j] = candidates[j], candidates[i]
	})

	// nearest[i] is candidate i's smallest distance so far to have and to
	// what is taken; -1 once it is taken.
	nearest := make([]int, len(candidates))
	for i, c := range candidates {
		nearest[i] = math.MaxInt
		for _, h := range haveNormal {
			nearest[i] = min(nearest[i], Distance(sp.arrangements[c], h))
		}
	}

	var made []Made
	for len(made) < n {
		best := -1
		for i := range candidates {
			if nearest[i] >= 0 && (best < 0 || nearest[i] > nearest[best]) {
				best = i
			}
		}
		if best < 0 {
			break
		}
		nearest[best] = -1
		taken := sp.arrangements[candidates[best]]
		made = append(made, Made{
			ID:          sp.ids[candidates[best]],
			Arrangement: clone(taken),
			Origin: Origin{
				By: "rules", Generator: Generator, Seed: seed,
				Choices: map[string]string{"source": "space"},
			},
		})
		for i, c := range candidates {
			if nearest[i] >= 0 {
				nearest[i] = min(nearest[i], Distance(sp.arrangements[c], taken))
			}
		}
	}
	return made
}
