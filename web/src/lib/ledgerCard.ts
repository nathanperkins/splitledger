export interface PersonalOpenExpenseLike {
  split_mode?: string | null;
  user_net_minor: number;
}

export interface PersonalSettledItemLike {
  split_mode?: string | null;
  splits?: Record<string, number> | null;
  user_net_minor: number;
  adjusted_delta_minor: number;
  removed_above_line: boolean;
}

export function isPersonalOpenExpense(exp: PersonalOpenExpenseLike): boolean {
  return exp.split_mode === 'personal' && exp.user_net_minor === 0;
}

export function isPersonalSettledItem(
  item: Pick<PersonalSettledItemLike, 'split_mode' | 'splits'>,
): boolean {
  return (
    item.split_mode === 'personal' &&
    Object.values(item.splits ?? {}).filter((v) => v > 0).length <= 1
  );
}

export function isDeemphasizedSettledPersonalItem(item: PersonalSettledItemLike): boolean {
  return (
    isPersonalSettledItem(item) &&
    item.user_net_minor === 0 &&
    item.adjusted_delta_minor === 0 &&
    !item.removed_above_line
  );
}
