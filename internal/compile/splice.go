package compile

import (
	"sort"
	"strconv"

	"github.com/pableeee/csraw"
)

// splice copies one window of a match into the compilation: ticks are moved, and
// everything a row names by number (round, player, weapon, place, grenade, fire) gets the
// number it has there.
type splice struct {
	b     *Builder
	src   *csraw.Match
	a, z  int32 // window of the source, z excluded
	shift int32
	start int32 // the clip's first tick; before a+shift when the past is told again
	round int16
	slots map[uint8]uint8

	projectiles, infernos map[uint32]uint32
	over                  map[uint32]int32 // source tick from which a grenade is not shown
}

// at moves a row into the compilation. False: it is outside the window.
func (s *splice) at(tick *int32, round *int16) bool {
	if *tick < s.a || *tick >= s.z {
		return false
	}
	*tick += s.shift
	*round = s.round
	return true
}

// who is the row's own player. False: the player is not in the clip.
func (s *splice) who(slot *uint8) bool {
	n, ok := s.slots[*slot]
	*slot = n
	return ok
}

// maybe is a player a row names as its cause; -1 for none or for one not in the clip.
func (s *splice) maybe(slot *int8) {
	if *slot >= 0 {
		if n, ok := s.slots[uint8(*slot)]; ok {
			*slot = int8(n)
			return
		}
	}
	*slot = -1
}

func (s *splice) weapon(id *uint8) { *id = s.b.weaponID(s.src.Header.Weapon(*id)) }
func (s *splice) place(id *uint8)  { *id = tableID(s.b.out.Header.PlaceTable, s.src.Header.Place(*id)) }

func (s *splice) projectile(id *uint32) {
	n, ok := s.projectiles[*id]
	if !ok {
		s.b.ids++
		n = s.b.ids
		s.projectiles[*id] = n
	}
	*id = n
}

func (b *Builder) weaponID(name string) uint8 { return tableID(b.out.Header.WeaponTable, name) }

// tableID finds a name in an id table of the header, or adds it. 0: no name, or the
// table is full.
func tableID(table map[string]string, name string) uint8 {
	if name == "" {
		return 0
	}
	for k, v := range table {
		if v == name {
			n, _ := strconv.Atoi(k)
			return uint8(n)
		}
	}
	n := len(table) + 1
	if n > 255 {
		return 0
	}
	table[strconv.Itoa(n)] = name
	return uint8(n)
}

// take appends the rows of src that fix accepts. fix works on a copy.
func take[T any](dst *[]T, src []T, fix func(*T) bool) {
	for i := range src {
		if r := src[i]; fix(&r) {
			*dst = append(*dst, r)
		}
	}
}

// kill fixes the players, weapons and places of a kill.
func (s *splice) kill(r *csraw.Kill) bool {
	if !s.who(&r.VictimSlot) {
		return false
	}
	s.maybe(&r.KillerSlot)
	s.maybe(&r.AssisterSlot)
	s.maybe(&r.AssistedFlashAttackerSlot)
	s.weapon(&r.WeaponID)
	s.weapon(&r.KillerActiveWeaponID)
	s.weapon(&r.VictimActiveWeaponID)
	s.place(&r.KillerPlaceID)
	s.place(&r.VictimPlaceID)
	return true
}

func (s *splice) copy() {
	o, m := s.b.out, s.src

	take(&o.PlayerSamples, m.PlayerSamples, func(r *csraw.PlayerSample) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.PlayerSlot) {
			return false
		}
		var seen uint16
		for from, to := range s.slots {
			if from < 16 && r.VisibleEnemiesMask&(1<<from) != 0 {
				seen |= 1 << to
			}
		}
		r.VisibleEnemiesMask = seen
		s.weapon(&r.ActiveWeaponID)
		s.place(&r.PlaceID)
		return true
	})
	take(&o.Kills, m.Kills, func(r *csraw.Kill) bool {
		return s.at(&r.Tick, &r.Round) && s.kill(r)
	})
	take(&o.Damages, m.Damages, func(r *csraw.Damage) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.VictimSlot) {
			return false
		}
		s.maybe(&r.AttackerSlot)
		s.weapon(&r.WeaponID)
		s.place(&r.AttackerPlaceID)
		s.place(&r.VictimPlaceID)
		s.projectile(&r.ProjectileID)
		return true
	})
	take(&o.WeaponFires, m.WeaponFires, func(r *csraw.WeaponFire) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.ShooterSlot) {
			return false
		}
		s.weapon(&r.WeaponID)
		return true
	})
	take(&o.Flashes, m.Flashes, func(r *csraw.Flash) bool {
		return s.at(&r.Tick, &r.Round) && s.who(&r.AttackerSlot) && s.who(&r.VictimSlot)
	})
	take(&o.FirstSights, m.FirstSights, func(r *csraw.FirstSight) bool {
		return s.at(&r.Tick, &r.Round) && s.who(&r.ObserverSlot) && s.who(&r.EnemySlot)
	})
	take(&o.GrenadeThrows, m.GrenadeThrows, func(r *csraw.GrenadeThrow) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.ThrowerSlot) {
			return false
		}
		s.place(&r.ThrowerPlaceID)
		s.projectile(&r.ProjectileID)
		return true
	})
	take(&o.GrenadeDetonations, m.GrenadeDetonations, func(r *csraw.GrenadeDetonate) bool {
		if !s.at(&r.Tick, &r.Round) {
			return false
		}
		s.projectile(&r.ProjectileID)
		return true
	})
	take(&o.ProjectileSamples, m.ProjectileSamples, func(r *csraw.ProjectileSample) bool {
		if t, ok := s.over[r.ProjectileID]; ok && r.Tick >= t || !s.at(&r.Tick, &r.Round) {
			return false
		}
		s.maybe(&r.OwnerSlot)
		s.projectile(&r.ProjectileID)
		return true
	})
	take(&o.BombActions, m.BombActions, func(r *csraw.BombAction) bool {
		if !s.at(&r.Tick, &r.Round) {
			return false
		}
		s.maybe(&r.PlayerSlot)
		return true
	})
	take(&o.ItemPickups, m.ItemPickups, func(r *csraw.ItemPickup) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.PlayerSlot) {
			return false
		}
		s.weapon(&r.ItemID)
		s.maybe(&r.FromSlot)
		return true
	})
	take(&o.ItemDrops, m.ItemDrops, func(r *csraw.ItemDrop) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.PlayerSlot) {
			return false
		}
		s.weapon(&r.ItemID)
		return true
	})
	take(&o.EquipChanges, m.EquipChanges, func(r *csraw.EquipChange) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.PlayerSlot) {
			return false
		}
		s.weapon(&r.WeaponID)
		s.weapon(&r.PrevWeaponID)
		return true
	})
	take(&o.Inventory, m.Inventory, func(r *csraw.InventoryItem) bool {
		if !s.at(&r.Tick, &r.Round) || !s.who(&r.PlayerSlot) {
			return false
		}
		s.weapon(&r.WeaponID)
		return true
	})
	// A fire that burns on past the clip ends with it.
	last := s.z - 1 + s.shift
	take(&o.Infernos, m.Infernos, func(r *csraw.Inferno) bool {
		if !s.at(&r.Tick, &r.Round) {
			return false
		}
		s.b.fires++
		s.infernos[r.InfernoID] = s.b.fires
		r.InfernoID = s.b.fires
		s.projectile(&r.ProjectileID)
		s.maybe(&r.ThrowerSlot)
		r.EndTick = min(r.EndTick+s.shift, last)
		return true
	})
	take(&o.InfernoFires, m.InfernoFires, func(r *csraw.InfernoFire) bool {
		id, ok := s.infernos[r.InfernoID]
		if !ok || !s.at(&r.Tick, &r.Round) {
			return false
		}
		r.InfernoID = id
		r.EndTick = min(r.EndTick+s.shift, last)
		return true
	})
	if s.b.sounds {
		names := m.SoundNameTable()
		take(&o.Sounds, m.Sounds, func(r *csraw.Sound) bool {
			if !s.at(&r.Tick, &r.Round) {
				return false
			}
			s.maybe(&r.PlayerSlot)
			if n, ok := names[r.SoundHash]; ok {
				s.b.names[r.SoundHash] = n
			}
			return true
		})
	}
	// The chat of the matches stays out: it names clips here.
}

const (
	c4Name    = "C4"
	flashName = "Flashbang"
)

type held struct {
	slot uint8 // of the compilation
	name string
}

// stock writes what the players own when the clip begins. In a match that follows from
// the rounds before; here those are of other players. Every item held at the freeze end
// is picked up at the clip's first tick, unless the clip shows it being bought, and so is
// the bomb. Who is dead before the freeze end picks up what they died with.
func (s *splice) stock(freezeEnd int32) {
	o, start := s.b.out, s.start

	items := map[held]int{}
	for i := range o.Inventory {
		if v := &o.Inventory[i]; v.Round == s.round && v.Reason == csraw.InventoryFreezeEnd {
			items[held{v.PlayerSlot, o.Header.Weapon(v.WeaponID)}] = int(v.Count)
		}
	}
	if len(items) == 0 { // an archive older than schema 2.5.0
		items = s.guess(freezeEnd)
		for _, h := range sorted(items) {
			o.Inventory = append(o.Inventory, csraw.InventoryItem{
				Tick: freezeEnd, Round: s.round, PlayerSlot: h.slot, Reason: csraw.InventoryFreezeEnd,
				WeaponID: s.b.weaponID(h.name), Count: uint8(items[h]),
			})
		}
	}

	for i := range o.Inventory {
		if v := &o.Inventory[i]; v.Round == s.round && v.Reason == csraw.InventoryDeath && v.Tick < freezeEnd {
			items[held{v.PlayerSlot, o.Header.Weapon(v.WeaponID)}] = int(v.Count)
		}
	}

	bombGiven := false
	for i := range o.ItemPickups {
		v := &o.ItemPickups[i]
		if v.Round != s.round || v.Tick > freezeEnd {
			continue
		}
		name := o.Header.Weapon(v.ItemID)
		if items[held{v.PlayerSlot, name}]--; name == c4Name && v.Tick == start {
			bombGiven = true
		}
	}

	give := func(h held) {
		p := csraw.ItemPickup{Tick: start, Round: s.round, PlayerSlot: h.slot, ItemID: s.b.weaponID(h.name), FromSlot: -1}
		if v := s.first(h.slot); v != nil {
			p.PosX, p.PosY, p.PosZ = v.PosX, v.PosY, v.PosZ
		}
		o.ItemPickups = append(o.ItemPickups, p)
	}
	for _, h := range sorted(items) {
		for n := items[h]; n > 0 && h.name != c4Name; n-- {
			give(h)
		}
	}
	if !bombGiven {
		for slot := uint8(0); slot < 2*perSide; slot++ { // the T side is on either half when a player is followed
			if v := s.first(slot); v != nil && v.Flags&csraw.FlagIsBombCarrier != 0 {
				give(held{slot, c4Name})
				break
			}
		}
	}
}

// first is the first sample of a player in the clip.
func (s *splice) first(slot uint8) *csraw.PlayerSample {
	var f *csraw.PlayerSample
	rows := s.b.out.PlayerSamples
	for i := len(rows) - 1; i >= 0 && rows[i].Round == s.round; i-- {
		if rows[i].PlayerSlot == slot && (f == nil || rows[i].Tick < f.Tick) {
			f = &rows[i]
		}
	}
	return f
}

// guess works out what the players held at the freeze end from what they use in the clip:
// every weapon in their hands and every grenade they throw that they did not pick up
// after it. What a player never touches is not known.
func (s *splice) guess(freezeEnd int32) map[held]int {
	o := s.b.out
	later := map[held]int32{} // first pickup after the freeze end
	for i := range o.ItemPickups {
		v := &o.ItemPickups[i]
		k := held{v.PlayerSlot, o.Header.Weapon(v.ItemID)}
		if t, ok := later[k]; v.Round == s.round && v.Tick > freezeEnd && (!ok || v.Tick < t) {
			later[k] = v.Tick
		}
	}

	out := map[held]int{}
	used := func(slot uint8, name string, tick int32) bool {
		k := held{slot, name}
		if t, ok := later[k]; name == "" || ok && t <= tick {
			return false
		}
		out[k] = max(out[k], 1)
		return true
	}

	for i := range o.PlayerSamples {
		if v := &o.PlayerSamples[i]; v.Round == s.round && v.Flags&csraw.FlagAlive != 0 {
			used(v.PlayerSlot, o.Header.Weapon(v.ActiveWeaponID), v.Tick)
		}
	}
	flashes := map[uint8]int{}
	for i := range o.WeaponFires {
		v := &o.WeaponFires[i]
		if v.Round != s.round {
			continue
		}
		if name := o.Header.Weapon(v.WeaponID); used(v.ShooterSlot, name, v.Tick) && name == flashName {
			flashes[v.ShooterSlot]++
		}
	}
	for slot, n := range flashes {
		out[held{slot, flashName}] = min(n, 2)
	}
	return out
}

func sorted(items map[held]int) []held {
	out := make([]held, 0, len(items))
	for h := range items {
		out = append(out, h)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].slot != out[j].slot {
			return out[i].slot < out[j].slot
		}
		return out[i].name < out[j].name
	})
	return out
}
