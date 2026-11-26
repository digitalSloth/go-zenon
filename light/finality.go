package light

import (
	"github.com/zenon-network/go-zenon/chain/nom"
	"github.com/zenon-network/go-zenon/common/types"
)

// VerifyFinal checks that run[0] is final under the trusted schedules,
// keyed by tick. run must be linked: each header's PreviousHash is the
// hash of the one before it, its height is one more, and its timestamp
// is later. Headers are checked in order, and checking stops at the
// first header whose tick has no schedule: later headers are neither
// checked nor counted. It returns the index of the first directly
// final header, or ErrNotFinal.
func VerifyFinal(p Params, schedules map[uint64]*TrustedSchedule, run []*nom.SignedMomentumHeader) (directlyFinal int, err error) {
	if len(run) == 0 {
		return 0, ErrNotFinal
	}
	for tick, s := range schedules {
		if s == nil || s.tick != tick {
			return 0, ErrScheduleTick
		}
	}

	ticks := make([]uint64, 0, len(run))
	// stamps holds the NextScheduleHash each checked tick states.
	stamps := make(map[uint64]types.Hash)
	for i, h := range run {
		if h == nil {
			return 0, ErrNotLinked
		}
		tick, _, err := p.TickSlot(h.TimestampUnix)
		if err != nil {
			return 0, err
		}
		s, ok := schedules[tick]
		if !ok {
			break
		}
		if i > 0 {
			prev := run[i-1]
			if h.PreviousHash != prev.Hash || h.Height != prev.Height+1 || h.TimestampUnix <= prev.TimestampUnix {
				return 0, ErrNotLinked
			}
		}
		if err := VerifyHeader(p, s, h); err != nil {
			return 0, err
		}
		if stamp, seen := stamps[tick]; seen && stamp != h.NextScheduleHash {
			return 0, ErrScheduleDisagree
		}
		stamps[tick] = h.NextScheduleHash
		if next, ok := schedules[tick+1]; ok && next.hash != h.NextScheduleHash {
			return 0, ErrScheduleDisagree
		}
		ticks = append(ticks, tick)
	}

	quorums := make(map[uint64]int)
	for i := range ticks {
		tick := ticks[i]
		q, ok := quorums[tick]
		if !ok {
			_, q = Quorum(&nom.ProducerSchedule{Producers: schedules[tick].producers})
			quorums[tick] = q
		}
		signers := make(map[types.Address]struct{})
		for j := i; j < len(ticks) && ticks[j] == tick; j++ {
			signers[types.PubKeyToAddress(run[j].PublicKey)] = struct{}{}
			if len(signers) >= q {
				return i, nil
			}
		}
	}
	return 0, ErrNotFinal
}

// NextScheduleHash checks that run[0], a header of s's tick, is final
// within that tick, and returns the schedule hash of the next tick
// that the run's headers commit to.
func NextScheduleHash(p Params, s *TrustedSchedule, run []*nom.SignedMomentumHeader) (types.Hash, error) {
	if s == nil {
		return types.Hash{}, ErrScheduleTick
	}
	i, err := VerifyFinal(p, map[uint64]*TrustedSchedule{s.tick: s}, run)
	if err != nil {
		return types.Hash{}, err
	}
	return run[i].NextScheduleHash, nil
}
