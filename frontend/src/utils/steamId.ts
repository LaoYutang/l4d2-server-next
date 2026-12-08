const steamId64Base = 76561197960265728n;
const maxAccountId = 4294967295n;

export function toSteamId64(steamId: string | null | undefined): string | null {
  if (typeof steamId !== 'string') return null;
  const id = steamId.trim();
  const steam2 = /^STEAM_[01]:([01]):([0-9]{1,10})$/.exec(id);
  if (steam2) {
    const accountId = BigInt(steam2[2]!) * 2n + BigInt(steam2[1]!);
    if (accountId > 0n && accountId <= maxAccountId) {
      return (steamId64Base + accountId).toString();
    }
  } else if (/^[0-9]{17}$/.test(id)) {
    const accountId = BigInt(id) - steamId64Base;
    if (accountId > 0n && accountId <= maxAccountId) return id;
  }
  return null;
}
