// Steam weapon IDs in the manager's default order.
const weaponLabels = new Map<string, string>([
  // Ranged
  ['smg', '乌兹'],
  ['smg_silenced', '消音'],
  ['smg_mp5', 'MP5'],
  ['pumpshotgun', '木喷'],
  ['shotgun_chrome', '铁喷'],
  ['pistol', '小手枪'],
  ['pistol_magnum', '马格南'],
  ['autoshotgun', '一代连喷'],
  ['shotgun_spas', '二代连喷'],
  ['rifle', 'M16'],
  ['rifle_ak47', 'AK47'],
  ['rifle_desert', '三连发'],
  ['rifle_sg552', 'sg552'],
  ['hunting_rifle', '猎枪'],
  ['sniper_scout', '鸟狙'],
  ['sniper_military', '军狙'],
  ['sniper_awp', '大狙'],
  ['rifle_m60', 'M60'],
  ['grenade_launcher', '榴弹'],
  ['machinegun', '固定机枪'],
  // Melee
  ['knife', '匕首'],
  ['machete', '砍刀'],
  ['katana', '武士刀'],
  ['tonfa', '警棍'],
  ['crowbar', '撬棍'],
  ['frying_pan', '平底锅'],
  ['baseball_bat', '棒球棍'],
  ['cricket_bat', '板球拍'],
  ['golfclub', '高尔夫球杆'],
  ['electric_guitar', '吉他'],
  ['shovel', '铁铲'],
  ['pitchfork', '草叉'],
  ['fireaxe', '消防斧'],
  ['chainsaw', '电锯'],
  ['melee', '通用近战'],
  // Throwables
  ['pipe_bomb', '土制炸弹'],
  ['molotov', '燃烧瓶'],
  ['vomitjar', '胆汁'],
]);

export function getSteamWeaponRows(weapons: Record<string, Record<string, number>> = {}) {
  const ids = new Set([...weaponLabels.keys(), ...Object.keys(weapons).sort()]);
  return [...ids]
    .filter((id) => Object.prototype.hasOwnProperty.call(weapons, id))
    .map((id) => ({ id, label: weaponLabels.get(id) ?? id, stats: weapons[id]! }));
}
