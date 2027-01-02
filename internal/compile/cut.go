package compile

import (
	"cmp"
	"slices"

	"github.com/pable/go-cs-metrics/internal/swing"
	"github.com/pableeee/csraw"
)

// A clip can begin in the middle of a round (Clip.At). What the round had done by then is
// told again in the freeze time of the clip: everybody stands where they are at the cut,
// with the health and the items they have there, and the deaths, the plant, the smokes
// and the fires that are behind the cut happen at once, one second or more before the
// clip goes on. What is in the air at the cut is thrown there.

const (
	// seedTicks is the part of the first clip that comes from another recording when the
	// archive is hydrated; nothing that is told again may lie in it.
	seedTicks = 72
	// smokeSeconds is how long a smoke covers anything. Its cloud lasts that long from
	// the tick it is told again, so the grenade is taken away when the real one is over.
	smokeSeconds = 18
)

// DeathTick is the tick at which a player dies in a round, before the round is decided.
// 0: the player survives it, or is not in the match.
func DeathTick(m *csraw.Match, round int, steamID string) int32 {
	slot := -1
	for _, p := range m.Header.Players {
		if p.SteamID == steamID {
			slot = int(p.Slot)
		}
	}
	for _, r := range m.Header.Rounds {
		if r.N != round {
			continue
		}
		for i := range m.Kills {
			if k := &m.Kills[i]; int(k.VictimSlot) == slot && int(k.Round) == round && k.Tick >= int32(r.FreezeEndTick) && k.Tick <= int32(r.EndTick) {
				return k.Tick
			}
		}
	}
	return 0
}

// stage writes the freeze time of a clip that begins at tick s.a of its source, in the
// middle of round r. s.start is the clip's first tick.
func (s *splice) stage(r *csraw.Round) {
	o, m := s.b.out, s.src
	from, play := int32(r.FreezeEndTick), s.a+s.shift

	// told is where the past is told.
	told := s.start + 2*s.b.every
	if s.start < seedTicks {
		told = s.start + seedTicks
	}

	// Who died, and everybody's last sample before the cut.
	dead := map[uint8]*csraw.Kill{}
	for i := range m.Kills {
		if k := &m.Kills[i]; k.Tick >= from && k.Tick < s.a {
			dead[k.VictimSlot] = k
		}
	}
	last := map[uint8]*csraw.PlayerSample{}
	var carrier *csraw.PlayerSample // the last to have the bomb
	for i := range m.PlayerSamples {
		v := &m.PlayerSamples[i]
		if _, ok := s.slots[v.PlayerSlot]; !ok || v.Tick < from || v.Tick > s.a || v.Flags&csraw.FlagAlive == 0 {
			continue
		}
		if l := last[v.PlayerSlot]; l == nil || v.Tick > l.Tick {
			last[v.PlayerSlot] = v
		}
		if v.Flags&csraw.FlagIsBombCarrier != 0 && (carrier == nil || v.Tick >= carrier.Tick) {
			carrier = v
		}
	}

	var plant *csraw.BombAction
	for i := range m.BombActions {
		if v := &m.BombActions[i]; v.Action == csraw.BombActionPlantComplete && v.Tick >= from && v.Tick < s.a {
			plant = v
		}
	}
	bomb := -1 // who has it when the clip begins
	if carrier != nil {
		bomb = int(carrier.PlayerSlot)
	}
	if plant != nil && plant.PlayerSlot >= 0 {
		bomb = int(plant.PlayerSlot)
	}

	slots := make([]uint8, 0, len(last))
	for slot := range last {
		slots = append(slots, slot)
	}
	slices.SortFunc(slots, func(a, b uint8) int { return cmp.Compare(s.slots[a], s.slots[b]) })

	deathTick := told
	if plant != nil {
		deathTick += s.b.every // who planted it may be among them
	}

	for tick := s.start; tick < play; tick += s.b.every {
		for _, slot := range slots {
			v, k := *last[slot], dead[slot]
			if k != nil && tick > deathTick || k == nil && v.Tick < s.a-2*s.b.every {
				continue // dead, or gone from the game
			}
			if k != nil {
				v.PosX, v.PosY, v.PosZ = k.VictimPosX, k.VictimPosY, k.VictimPosZ
			}

			v.Flags &^= csraw.FlagIsBombCarrier | csraw.FlagIsPlanting | csraw.FlagIsDefusing | csraw.FlagIsBlind
			lies := plant != nil || k != nil || last[slot].Flags&csraw.FlagIsBombCarrier == 0
			if int(slot) == bomb && (!lies || tick <= told) {
				v.Flags |= csraw.FlagIsBombCarrier
			}

			v.Tick, v.Round, v.PlayerSlot = tick, s.round, s.slots[slot]
			v.VelX, v.VelY, v.VelZ, v.FlashRemainingMS, v.VisibleEnemiesMask = 0, 0, 0, 0, 0
			v.LastShotTickOffset, v.LastDamageTickOffset = 255, 255
			s.weapon(&v.ActiveWeaponID)
			s.place(&v.PlaceID)
			o.PlayerSamples = append(o.PlayerSamples, v)
		}
	}

	if plant != nil {
		v := *plant
		v.Tick, v.Round = told, s.round
		s.maybe(&v.PlayerSlot)
		o.BombActions = append(o.BombActions, v)
	}
	// An action that is under way at the cut begins there.
	for _, slot := range slots {
		v := last[slot]
		action := csraw.BombActionPlantBegin
		switch {
		case dead[slot] != nil:
			continue
		case v.Flags&csraw.FlagIsDefusing != 0:
			action = csraw.BombActionDefuseBegin
		case v.Flags&csraw.FlagIsPlanting == 0:
			continue
		}
		var begin *csraw.BombAction
		for i := range m.BombActions {
			if b := &m.BombActions[i]; b.Action == action && b.PlayerSlot == int8(slot) && b.Tick >= from && b.Tick < s.a {
				begin = b
			}
		}
		if begin != nil {
			b := *begin
			b.Tick, b.Round = play, s.round
			s.maybe(&b.PlayerSlot)
			o.BombActions = append(o.BombActions, b)
		}
	}

	carries := -1
	if carrier != nil && plant == nil && dead[carrier.PlayerSlot] == nil && carrier == last[carrier.PlayerSlot] {
		carries = bomb
	}
	s.stageItems(r, play, deathTick, slots, dead, carries)

	for i := range m.Kills {
		k := m.Kills[i]
		if k.Tick < from || k.Tick >= s.a || !s.kill(&k) {
			continue
		}
		k.Tick, k.Round = deathTick, s.round
		o.Kills = append(o.Kills, k)
	}

	s.stageGrenades(from, told, play)

	for i := range m.Flashes {
		v := m.Flashes[i]
		left := int32(v.FlashDurationMS) - int32(float64(s.a-v.Tick)*1000/m.Header.Tickrate)
		if v.Tick < from || v.Tick >= s.a || left <= 0 || dead[v.VictimSlot] != nil || !s.who(&v.AttackerSlot) || !s.who(&v.VictimSlot) {
			continue
		}
		v.Tick, v.Round, v.FlashDurationMS = play, s.round, uint16(left)
		o.Flashes = append(o.Flashes, v)
	}
}

// stageItems writes what everybody owns: the living as the snapshot a round has at its
// freeze end, the dead as the one of their death. An archive older than schema 2.5.0 has
// no snapshots; stock then works the items out. bomb is who carries the bomb at the cut,
// -1 for nobody.
func (s *splice) stageItems(r *csraw.Round, play, deathTick int32, slots []uint8, dead map[uint8]*csraw.Kill, bomb int) {
	o, m, from := s.b.out, s.src, int32(r.FreezeEndTick)
	if len(m.Inventory) == 0 {
		return
	}

	for _, slot := range slots {
		if k := dead[slot]; k != nil {
			for _, v := range m.Inventory {
				if v.PlayerSlot != slot || v.Tick != k.Tick || v.Reason != csraw.InventoryDeath {
					continue
				}
				v.Tick, v.Round, v.PlayerSlot = deathTick, s.round, s.slots[slot]
				s.weapon(&v.WeaponID)
				o.Inventory = append(o.Inventory, v)
			}
			continue
		}

		items, clips := inventoryAt(m, slot, from, s.a, int32(r.EndTick))
		ids := make([]uint8, 0, len(items))
		for id := range items {
			// The carrier bit of the samples says who has the bomb, sooner than any row.
			if m.Header.Weapon(id) != c4Name {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		if int(slot) == bomb {
			o.Inventory = append(o.Inventory, csraw.InventoryItem{
				Tick: play, Round: s.round, PlayerSlot: s.slots[slot], Reason: csraw.InventoryFreezeEnd, WeaponID: s.b.weaponID(c4Name), Count: 1,
			})
		}
		for _, id := range ids {
			o.Inventory = append(o.Inventory, csraw.InventoryItem{
				Tick: play, Round: s.round, PlayerSlot: s.slots[slot], Reason: csraw.InventoryFreezeEnd,
				WeaponID: s.b.weaponID(m.Header.Weapon(id)), Count: items[id], ClipAmmo: clips[id],
			})
		}
	}
}

// inventoryAt is what a living player holds just before a tick, by weapon id, and the
// rounds in each magazine: the last snapshot before it, and what was picked up, dropped
// and thrown since. Not every swap has a row, so the next snapshot corrects that: what it
// has was there unless it was picked up after the tick, and what it lacks was not there
// unless it was dropped, thrown or swapped after it. The magazine is the last one seen
// since the gun was picked up, in a snapshot, a shot or a sample with the gun in the
// hands; of a gun not seen by then, what its next shot or the next snapshot tells. The round is from its freeze end, the
// tick from, to the tick end.
func inventoryAt(m *csraw.Match, slot uint8, from, tick, end int32) (items, clips map[uint8]uint8) {
	items, clips = map[uint8]uint8{}, map[uint8]uint8{}

	// seen is when each magazine in clips was seen.
	seen := map[uint8]int32{}
	look := func(id, ammo uint8, at int32) {
		if t, ok := seen[id]; !ok || at >= t {
			clips[id], seen[id] = ammo, at
		}
	}

	prev, next := int32(-1), int32(-1)
	for i := range m.Inventory {
		v := &m.Inventory[i]
		switch {
		case v.PlayerSlot != slot || v.Tick < from || v.Tick > end:
		case v.Tick < tick:
			prev = max(prev, v.Tick)
		case next < 0 || v.Tick < next:
			next = v.Tick
		}
	}
	for i := range m.Inventory {
		if v := &m.Inventory[i]; v.PlayerSlot == slot && v.Tick == prev {
			items[v.WeaponID] = max(v.Count, 1)
			look(v.WeaponID, v.ClipAmmo, prev)
		}
	}
	since := max(prev, from)

	type change struct {
		tick int32
		id   uint8
		add  bool
	}
	var changes []change
	kind := func(id uint8) gunKind { return gunKindOf(m.Header.Weapon(id)) }
	later, left := map[uint8]bool{}, map[uint8]bool{} // picked up and gone after the tick
	swapped := map[gunKind]bool{}
	for i := range m.PlayerSamples {
		v := &m.PlayerSamples[i]
		// 0 in a sample can also mean that it was not recorded; the last shot says empty.
		if v.PlayerSlot == slot && v.Tick >= from && v.Tick < tick && v.ClipAmmo > 0 && kind(v.ActiveWeaponID) != notAGun {
			look(v.ActiveWeaponID, v.ClipAmmo, v.Tick)
		}
	}
	shot := map[uint8]*csraw.WeaponFire{} // the first one after the tick
	for i := range m.ItemPickups {
		v := &m.ItemPickups[i]
		switch {
		case v.PlayerSlot != slot:
		case v.Tick > since && v.Tick < tick:
			changes = append(changes, change{v.Tick, v.ItemID, true})
		case v.Tick >= tick && v.Tick <= next:
			later[v.ItemID], swapped[kind(v.ItemID)] = true, true
		}
	}
	for i := range m.ItemDrops {
		switch v := &m.ItemDrops[i]; {
		case v.PlayerSlot != slot || v.Tick <= since:
		case v.Tick < tick:
			changes = append(changes, change{v.Tick, v.ItemID, false})
		case v.Tick <= next:
			left[v.ItemID] = true
		}
	}
	for i := range m.WeaponFires {
		v := &m.WeaponFires[i]
		grenade := isGrenade(m.Header.Weapon(v.WeaponID))
		switch {
		case v.ShooterSlot != slot || v.Tick <= since:
		case v.Tick >= tick:
			if f := shot[v.WeaponID]; kind(v.WeaponID) != notAGun && v.Tick <= end && (f == nil || v.Tick < f.Tick) {
				shot[v.WeaponID] = v
			}
			left[v.WeaponID] = left[v.WeaponID] || grenade && v.Tick <= next
		case grenade:
			changes = append(changes, change{v.Tick, v.WeaponID, false})
		default:
			look(v.WeaponID, v.ClipAmmoAfter, v.Tick)
		}
	}
	// A swap drops the old weapon and takes the new one in the same tick.
	slices.SortStableFunc(changes, func(a, b change) int {
		if a.tick != b.tick {
			return cmp.Compare(a.tick, b.tick)
		}
		return cmp.Compare(b2i(a.add), b2i(b.add))
	})
	for _, c := range changes {
		switch {
		case !c.add && items[c.id] > 1:
			items[c.id]--
		case !c.add:
			delete(items, c.id)
		case m.Header.Weapon(c.id) == flashName:
			items[c.id] = min(items[c.id]+1, 2)
		default:
			for id := range items { // a new gun takes the place of the one of its kind
				if k := kind(id); k != notAGun && k == kind(c.id) {
					delete(items, id)
				}
			}
			items[c.id] = 1
			if t, ok := seen[c.id]; ok && t < c.tick { // that was another gun of the same name
				delete(clips, c.id)
				delete(seen, c.id)
			}
		}
	}

	// The next shot is a guess if the gun is picked up or reloaded in between.
	for id, f := range shot {
		if _, ok := seen[id]; !ok && !later[id] {
			clips[id] = f.ClipAmmoAfter + 1
		}
	}
	if next < 0 {
		return items, clips
	}
	has := map[uint8]uint8{}
	for i := range m.Inventory {
		if v := &m.Inventory[i]; v.PlayerSlot == slot && v.Tick == next {
			has[v.WeaponID] = max(v.Count, 1)
			if _, ok := clips[v.WeaponID]; !ok && !later[v.WeaponID] {
				clips[v.WeaponID] = v.ClipAmmo
			}
		}
	}
	for id, n := range has {
		if !later[id] {
			items[id] = max(items[id], n)
		}
	}
	for id := range items {
		if k := kind(id); has[id] == 0 && !left[id] && (k == notAGun || !swapped[k]) {
			delete(items, id)
		}
	}
	return items, clips
}

type gunKind uint8

const (
	notAGun gunKind = iota
	primary
	pistol
)

// gunKindOf tells the two places a gun can have. A player holds one of each.
func gunKindOf(name string) gunKind {
	switch swing.WeaponClass(name) {
	case "rifle", "sniper", "smg", "shotgun":
		return primary
	case "pistol", "heavy_pistol":
		return pistol
	}
	if name == "M249" || name == "Negev" {
		return primary
	}
	return notAGun
}

func b2i(b bool) int {
	if b {
		return 1
	}
	return 0
}

func isGrenade(name string) bool {
	switch name {
	case flashName, "Smoke Grenade", "HE Grenade", "Molotov", "Incendiary Grenade", "Decoy Grenade":
		return true
	}
	return false
}

// stageGrenades writes the smokes and fires that are there at the cut, and what flies.
func (s *splice) stageGrenades(from, told, play int32) {
	o, m := s.b.out, s.src

	every := int32(1) // ticks between two samples of a grenade
	if hz := m.Header.Sampling.ProjectileHz; hz > 0 {
		every = max(1, int32(m.Header.Tickrate)/int32(hz))
	}

	popped := map[uint32]*csraw.GrenadeDetonate{}
	for i := range m.GrenadeDetonations {
		v := &m.GrenadeDetonations[i]
		if p := popped[v.ProjectileID]; v.Tick < s.a && (p == nil || v.Tick < p.Tick) {
			popped[v.ProjectileID] = v
		}
	}
	// Where a grenade is just before the cut, and whether it is still there after it.
	where, there := map[uint32]*csraw.ProjectileSample{}, map[uint32]bool{}
	for i := range m.ProjectileSamples {
		v := &m.ProjectileSamples[i]
		if v.Kind != csraw.ProjectileKindGrenade || v.Tick < from {
			continue
		}
		if v.Tick >= s.a {
			there[v.ProjectileID] = true
		} else if w := where[v.ProjectileID]; w == nil || v.Tick >= w.Tick {
			where[v.ProjectileID] = v
		}
	}

	for i := range m.GrenadeThrows {
		g := m.GrenadeThrows[i]
		d, w := popped[g.ProjectileID], where[g.ProjectileID]
		if g.ProjectileID == 0 || g.Tick < from || g.Tick >= s.a || !there[g.ProjectileID] || w == nil || !s.who(&g.ThrowerSlot) {
			continue
		}
		old := g.ProjectileID
		s.place(&g.ThrowerPlaceID)

		switch {
		case d == nil: // it flies
			g.Tick = play
			g.ThrowPosX, g.ThrowPosY, g.ThrowPosZ = w.PosX, w.PosY, w.PosZ
			g.ThrowVelX, g.ThrowVelY, g.ThrowVelZ = w.VelX, w.VelY, w.VelZ
		case g.GrenadeType == csraw.GrenadeSmoke:
			over := d.Tick + int32(smokeSeconds*m.Header.Tickrate)
			if over <= s.a {
				s.over[old] = s.a // nothing of it is shown
				continue
			}
			s.over[old] = over

			g.Tick = told
			g.ThrowPosX, g.ThrowPosY, g.ThrowPosZ = d.PosX, d.PosY, d.PosZ
			g.ThrowVelX, g.ThrowVelY, g.ThrowVelZ = 0, 0, 0
			pop := *d
			pop.Tick, pop.Round = told+4, s.round
			s.projectile(&pop.ProjectileID)
			o.GrenadeDetonations = append(o.GrenadeDetonations, pop)

			for t := told; t < play; t += every {
				v := *w
				v.Tick, v.Round = t, s.round
				v.PosX, v.PosY, v.PosZ, v.VelX, v.VelY, v.VelZ = d.PosX, d.PosY, d.PosZ, 0, 0, 0
				s.maybe(&v.OwnerSlot)
				s.projectile(&v.ProjectileID)
				o.ProjectileSamples = append(o.ProjectileSamples, v)
			}
		default: // it went off, or it is a decoy
			s.over[old] = s.a
			continue
		}

		g.Round = s.round
		s.projectile(&g.ProjectileID)
		o.GrenadeThrows = append(o.GrenadeThrows, g)
	}

	end := s.z - 1 + s.shift
	for i := range m.Infernos {
		v := m.Infernos[i]
		if v.Tick < from || v.Tick >= s.a || v.EndTick <= s.a {
			continue
		}
		s.b.fires++
		s.infernos[v.InfernoID] = s.b.fires
		v.Tick, v.Round, v.EndTick = told, s.round, min(v.EndTick+s.shift, end)
		v.InfernoID, v.ProjectileID = s.b.fires, 0
		s.maybe(&v.ThrowerSlot)
		o.Infernos = append(o.Infernos, v)
	}
	for i := range m.InfernoFires {
		v := m.InfernoFires[i]
		id, ok := s.infernos[v.InfernoID]
		if !ok || v.Tick >= s.a || v.EndTick <= s.a {
			continue
		}
		v.Tick, v.Round, v.EndTick, v.InfernoID = told, s.round, min(v.EndTick+s.shift, end), id
		o.InfernoFires = append(o.InfernoFires, v)
	}
}
