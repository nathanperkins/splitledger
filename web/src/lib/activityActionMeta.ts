export type ActivityGroupActionBucket =
  | 'expense_created'
  | 'expense_edited'
  | 'expense_deleted'
  | 'expense_restored'
  | 'refund_created'
  | 'refund_updated'
  | 'refund_deleted'
  | 'refund_restored'
  | 'refund_converted'
  | 'comment_created'
  | 'recurring_created'
  | 'recurring_linked'
  | 'recurring_created_and_linked'
  | 'recurring_updated'
  | 'recurring_stopped'
  | 'recurring_resumed'
  | 'recurring_unlinked'
  | 'recurring_skipped'
  | 'group_categories_updated';

export interface ActionBucketMeta {
  label: string;
  badgeClass: string;
  verb: string;
  nounPlural: string;
}

export const ACTION_BUCKET_META: Readonly<Record<ActivityGroupActionBucket, ActionBucketMeta>> = {
  expense_created: {
    label: 'created',
    badgeClass: '',
    verb: 'added',
    nounPlural: 'expenses',
  },
  expense_edited: {
    label: 'edited',
    badgeClass: 'badge-warn',
    verb: 'edited',
    nounPlural: 'expenses',
  },
  expense_deleted: {
    label: 'deleted',
    badgeClass: 'badge-danger',
    verb: 'deleted',
    nounPlural: 'expenses',
  },
  expense_restored: {
    label: 'restored',
    badgeClass: 'badge-ok',
    verb: 'restored',
    nounPlural: 'expenses',
  },
  refund_created: {
    label: 'refund created',
    badgeClass: 'badge-warn',
    verb: 'added',
    nounPlural: 'refunds',
  },
  refund_updated: {
    label: 'refund updated',
    badgeClass: 'badge-warn',
    verb: 'updated',
    nounPlural: 'refunds',
  },
  refund_deleted: {
    label: 'refund deleted',
    badgeClass: 'badge-danger',
    verb: 'deleted',
    nounPlural: 'refunds',
  },
  refund_restored: {
    label: 'refund restored',
    badgeClass: 'badge-ok',
    verb: 'restored',
    nounPlural: 'refunds',
  },
  refund_converted: {
    label: 'refund converted',
    badgeClass: 'badge-accent',
    verb: 'converted',
    nounPlural: 'expenses to refunds',
  },
  comment_created: {
    label: 'comment',
    badgeClass: '',
    verb: 'commented on',
    nounPlural: 'expenses',
  },
  recurring_created: {
    label: 'recurring created',
    badgeClass: 'badge-ok',
    verb: 'created',
    nounPlural: 'recurring bills',
  },
  recurring_linked: {
    label: 'recurring linked',
    badgeClass: 'badge-ok',
    verb: 'linked',
    nounPlural: 'recurring bill links',
  },
  recurring_created_and_linked: {
    label: 'recurring',
    badgeClass: 'badge-ok',
    verb: 'created and linked',
    nounPlural: 'recurring items',
  },
  recurring_updated: {
    label: 'recurring updated',
    badgeClass: 'badge-warn',
    verb: 'updated',
    nounPlural: 'recurring bills',
  },
  recurring_stopped: {
    label: 'recurring stopped',
    badgeClass: 'badge-danger',
    verb: 'stopped',
    nounPlural: 'recurring bills',
  },
  recurring_resumed: {
    label: 'recurring resumed',
    badgeClass: 'badge-ok',
    verb: 'resumed',
    nounPlural: 'recurring bills',
  },
  recurring_unlinked: {
    label: 'recurring unlinked',
    badgeClass: 'badge-warn',
    verb: 'unlinked',
    nounPlural: 'recurring bill unlinks',
  },
  recurring_skipped: {
    label: 'recurring skipped',
    badgeClass: 'badge-warn',
    verb: 'skipped',
    nounPlural: 'recurring bills',
  },
  group_categories_updated: {
    label: 'group updated',
    badgeClass: 'badge-warn',
    verb: 'updated categories',
    nounPlural: 'changes',
  },
};

export function actionBadgeClass(action: string): string {
  switch (action) {
    case 'deleted':
    case 'refund_deleted':
    case 'recurring_stopped':
      return 'badge-danger';
    case 'settled':
    case 'refund_confirmed':
    case 'refund_restored':
    case 'restored':
    case 'recurring_created':
    case 'recurring_linked':
    case 'recurring_resumed':
    case 'member_joined':
      return 'badge-ok';
    case 'edited':
    case 'bulk_edited':
    case 'refund_created':
    case 'refund_updated':
    case 'recurring_skipped':
    case 'recurring_updated':
    case 'recurring_unlinked':
    case 'default_split_updated':
    case 'group_updated':
      return 'badge-warn';
    case 'invite_created':
    case 'member_merged':
    case 'imported':
    case 'refund_converted':
      return 'badge-accent';
    default:
      return '';
  }
}
