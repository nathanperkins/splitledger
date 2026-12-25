import { useEffect, useRef, useState, type FormEvent } from 'react';
import {
  api,
  ApiError,
  type EditPreviewResponse,
  type ExpenseDetailDTO,
  type ExpenseEditFields,
  type GroupMemberDTO,
  type RecurringRuleDTO,
} from '../api/client';
import {
  minorToInputValue,
  formatMinor,
  formatSignedMinor,
  parseDecimalToMinor,
  receiptPreviewUrl,
} from '../lib/money';
import { formatEventDate, formatShortDate } from '../lib/dates';
import { formatExpenseTitle, formatRefundTitle, splitExpenseDisplay } from '../lib/expenseLabel';
import { AddRefundDialog } from './AddRefundDialog';
import { EmojiReactions } from './EmojiReactions';
import {
  compileMetadataDraft,
  createMetadataPairsFromRecord,
  MetadataPairsEditor,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { UserAvatar } from './UserAvatar';
import { ModalDialog } from './ModalDialog';
import {
  compileSplitDraft,
  computeItemizedGrandTotalMinor,
  createInitialSplitDraft,
  SplitEditor,
  type SplitDraftState,
  type SplitMode,
} from './SplitEditor';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';

interface ItemDetailViewProps {
  groupId: string;
  expenseId: string;
  members: GroupMemberDTO[];
  groupCategories: string[];
  suggestedTags?: string[];
  suggestedMetadataKeys?: string[];
  recurringRules?: RecurringRuleDTO[];
  currentUserId: string;
  currentUserName: string;
  backLabel?: string;
  onBack: () => void;
  onOpenRecurring?: (ruleId: string) => void;
  onMutated: () => void;
}

function buildEditPayload(
  payee: string,
  desc: string,
  expDate: string,
  paidBy: string,
  category: string,
  tagsText: string,
  metadataPairs: MetadataPairRow[],
  draft: SplitDraftState,
  members: GroupMemberDTO[],
  amountDollars: string,
): { body?: ExpenseEditFields; error?: string } {
  const trimmedPayee = payee.trim();
  const trimmedDesc = desc.trim();
  if (!trimmedPayee && !trimmedDesc) {
    return { error: 'Enter a payee, a description, or both.' };
  }
  const compiledMeta = compileMetadataDraft(metadataPairs);
  if (compiledMeta.error) {
    return { error: compiledMeta.error };
  }
  const amountMinor =
    draft.mode === 'itemized' ? null : parseDecimalToMinor(amountDollars);
  const compiled = compileSplitDraft(draft, members, amountMinor);
  if (compiled.error || !compiled.payload) {
    return { error: compiled.error ?? 'Invalid split configuration.' };
  }

  const tags = parseTagsText(tagsText);

  return {
    body: {
      payee: trimmedPayee,
      description: trimmedDesc,
      expense_date: expDate,
      paid_by_user_id: paidBy,
      category: category || undefined,
      tags,
      metadata: compiledMeta.metadata ?? {},
      split_mode: compiled.payload.split_mode,
      amount_minor: compiled.payload.amount_minor,
      participants: compiled.payload.participants,
      percents: compiled.payload.percents,
      exact_minor: compiled.payload.exact_minor,
      shares: compiled.payload.shares,
      items: compiled.payload.items,
      tax_minor: compiled.payload.tax_minor,
      tip_minor: compiled.payload.tip_minor,
    },
  };
}

function displayHistoryDate(event: string, summary: string, detail: string, createdAt: string): string {
  if (
    event === 'created' ||
    event === 'settled' ||
    event === 'refund_created' ||
    event === 'refund_confirmed' ||
    event === 'refund_updated' ||
    event === 'refund_deleted' ||
    event === 'refund_restored'
  ) {
    const match = /\b(\d{4}-\d{2}-\d{2})\b/.exec(detail) ?? /\b(\d{4}-\d{2}-\d{2})\b/.exec(summary);
    if (match) {
      return formatShortDate(match[1]);
    }
  }
  return formatEventDate(createdAt);
}

export function ItemDetailView({
  groupId,
  expenseId,
  members,
  groupCategories,
  suggestedTags = [],
  suggestedMetadataKeys = [],
  recurringRules = [],
  currentUserId,
  currentUserName,
  backLabel = 'Back to Ledger',
  onBack,
  onOpenRecurring,
  onMutated,
}: ItemDetailViewProps) {
  const [detail, setDetail] = useState<ExpenseDetailDTO | null>(null);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState('');
  const [actionError, setActionError] = useState('');

  // Read-only by default — intentional Edit mode toggled via Edit button.
  const [isEditing, setIsEditing] = useState(false);
  const [editPayee, setEditPayee] = useState('');
  const [editDesc, setEditDesc] = useState('');
  const [editMissingName, setEditMissingName] = useState(false);
  const editPayeeRef = useRef<HTMLInputElement>(null);
  const [editDate, setEditDate] = useState('');
  const [editDollars, setEditDollars] = useState('');
  const [editPaidBy, setEditPaidBy] = useState('');
  const [editCategory, setEditCategory] = useState('');
  const [editTags, setEditTags] = useState('');
  const [editMetadataPairs, setEditMetadataPairs] = useState<MetadataPairRow[]>([]);
  const [editSplit, setEditSplit] = useState<SplitDraftState>(() =>
    createInitialSplitDraft(members),
  );
  const [preview, setPreview] = useState<EditPreviewResponse | null>(null);
  const [previewNote, setPreviewNote] = useState('');
  const [saving, setSaving] = useState(false);

  const [commentText, setCommentText] = useState('');
  const [postingComment, setPostingComment] = useState(false);
  const [mutatingDelete, setMutatingDelete] = useState(false);
  const [addRefundOpen, setAddRefundOpen] = useState(false);
  const [receiptModalOpen, setReceiptModalOpen] = useState(false);
  const [receiptImgError, setReceiptImgError] = useState(false);
  const [mutatingRefundIds, setMutatingRefundIds] = useState<Set<string>>(() => new Set());
  const mutatingRefundIdsRef = useRef<Set<string>>(new Set());
  const [recurringPickerOpen, setRecurringPickerOpen] = useState(false);
  const [selectedRuleId, setSelectedRuleId] = useState('');
  const [mutatingRecurringLink, setMutatingRecurringLink] = useState(false);
  const refreshSeqRef = useRef(0);

  // Guard async handlers against stale groupId/expenseId switches or unmounts.
  const contextKey = `${groupId}:${expenseId}`;
  const activeKeyRef = useRef(contextKey);
  activeKeyRef.current = contextKey;

  useEffect(() => {
    const mountedKey = `${groupId}:${expenseId}`;
    activeKeyRef.current = mountedKey;
    refreshSeqRef.current += 1;
    mutatingRefundIdsRef.current.clear();
    setMutatingRefundIds(new Set());
    const controller = new AbortController();
    setLoading(true);
    setLoadError('');
    setIsEditing(false);
    setAddRefundOpen(false);
    setReceiptModalOpen(false);
    setReceiptImgError(false);
    setActionError('');
    setCommentText('');
    api
      .getExpense(groupId, expenseId, controller.signal)
      .then((res) => {
        if (!controller.signal.aborted && activeKeyRef.current === mountedKey) {
          setDetail(res);
          setLoading(false);
        }
      })
      .catch((err) => {
        if (controller.signal.aborted || activeKeyRef.current !== mountedKey) {
          return;
        }
        setLoadError(err instanceof Error ? err.message : 'Failed to load expense.');
        setLoading(false);
      });
    return () => {
      activeKeyRef.current = '';
      controller.abort();
    };
  }, [groupId, expenseId]);

  useEffect(() => {
    setReceiptImgError(false);
  }, [detail?.receipt_uri, detail?.deleted_at]);

  const startEdit = () => {
    if (!detail) {
      return;
    }
    const mode = detail.split_mode as SplitMode;
    const percents: Record<string, number> = {};
    const shares: Record<string, number> = {};
    const exacts: Record<string, number> = {};
    const participants: string[] = [];
    for (const sp of detail.splits) {
      participants.push(sp.user_id);
      if (mode === 'percent') {
        percents[sp.user_id] = sp.share_value;
      } else if (mode === 'shares') {
        shares[sp.user_id] = sp.share_value;
      } else if (mode === 'exact') {
        exacts[sp.user_id] = sp.owed_minor;
      }
    }
    setEditPayee(detail.payee ?? '');
    setEditDesc(detail.description);
    setEditDate(detail.expense_date);
    setEditDollars(minorToInputValue(detail.amount_minor));
    setEditPaidBy(detail.paid_by_user_id);
    setEditCategory(detail.category || 'Other');
    setEditTags(detail.tags.join(', '));
    setEditMetadataPairs(createMetadataPairsFromRecord(detail.metadata));
    setEditSplit(
      createInitialSplitDraft(members, mode, {
        participants,
        percents: mode === 'percent' ? percents : undefined,
        shares: mode === 'shares' ? shares : undefined,
        exacts: mode === 'exact' ? exacts : undefined,
        items: detail.items,
        taxMinor: detail.tax_minor,
        tipMinor: detail.tip_minor,
        amountMinor: detail.amount_minor,
      }),
    );
    setPreview(null);
    setPreviewNote('');
    setActionError('');
    setIsEditing(true);
  };

  // Debounced live edit preview against POST .../preview-edit (non-blocking).
  useEffect(() => {
    if (!isEditing || !detail) {
      return;
    }
    const compiled = buildEditPayload(
      editPayee,
      editDesc,
      editDate,
      editPaidBy,
      editCategory,
      editTags,
      editMetadataPairs,
      editSplit,
      members,
      editDollars,
    );
    if (compiled.error || !compiled.body) {
      setPreview(null);
      // Avoid flashing red validation errors while the user is clearing/typing required fields.
      setPreviewNote('');
      return;
    }
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      setPreviewNote('');
      api
        .previewEditExpense(groupId, expenseId, compiled.body!, controller.signal)
        .then((res) => {
          if (!controller.signal.aborted && activeKeyRef.current === contextKey) {
            setPreview(res);
          }
        })
        .catch((err) => {
          if (controller.signal.aborted || activeKeyRef.current !== contextKey) {
            return;
          }
          setPreview(null);
          setPreviewNote(
            err instanceof ApiError
              ? `Preview unavailable: ${err.message}`
              : 'Live preview temporarily unavailable — you can still save changes.',
          );
        });
    }, 180);

    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [
    isEditing,
    detail,
    groupId,
    expenseId,
    contextKey,
    editPayee,
    editDesc,
    editDate,
    editDollars,
    editPaidBy,
    editCategory,
    editTags,
    editMetadataPairs,
    editSplit,
    members,
  ]);

  const handleSaveEdit = async (e: FormEvent) => {
    e.preventDefault();
    const keyAtStart = contextKey;
    setEditMissingName(false);
    const compiled = buildEditPayload(
      editPayee,
      editDesc,
      editDate,
      editPaidBy,
      editCategory,
      editTags,
      editMetadataPairs,
      editSplit,
      members,
      editDollars,
    );
    if (compiled.error || !compiled.body) {
      if (compiled.error === 'Enter a payee, a description, or both.') {
        setEditMissingName(true);
        editPayeeRef.current?.focus();
      }
      setActionError(compiled.error ?? 'Please fix invalid fields.');
      return;
    }
    setSaving(true);
    setActionError('');
    try {
      const updated = await api.updateExpense(groupId, expenseId, compiled.body);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setDetail(updated);
      setIsEditing(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to save changes.',
        );
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        setSaving(false);
      }
    }
  };

  const handleDeleteOrRestore = async () => {
    if (!detail) {
      return;
    }
    const keyAtStart = contextKey;
    setMutatingDelete(true);
    setActionError('');
    try {
      const updated = detail.deleted_at
        ? await api.restoreExpense(groupId, expenseId)
        : await api.deleteExpense(groupId, expenseId);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setDetail(updated);
      setIsEditing(false);
      onMutated();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(err instanceof Error ? err.message : 'Action failed.');
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        setMutatingDelete(false);
      }
    }
  };

  const handlePostComment = async (e: FormEvent) => {
    e.preventDefault();
    const body = commentText.trim();
    if (!body) {
      return;
    }
    const keyAtStart = contextKey;
    setPostingComment(true);
    setActionError('');
    try {
      await api.createComment(groupId, expenseId, body);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      // Clear input strictly once POST succeeded so refresh errors cannot cause duplicate posts.
      setCommentText('');
      onMutated();
      try {
        const refreshed = await api.getExpense(groupId, expenseId);
        if (activeKeyRef.current === keyAtStart) {
          setDetail(refreshed);
        }
      } catch {
        if (activeKeyRef.current === keyAtStart) {
          setActionError('Comment posted, but failed to refresh timeline. Reload to view latest.');
        }
      }
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to post comment.',
        );
      }
    } finally {
      if (activeKeyRef.current === keyAtStart) {
        setPostingComment(false);
      }
    }
  };

  const handleToggleReaction = async (
    entityType: 'expense' | 'comment',
    entityId: string,
    emoji: string,
    currentlyReacted: boolean,
  ) => {
    const keyAtStart = contextKey;
    try {
      const res = currentlyReacted
        ? await api.removeReaction(groupId, entityType, entityId, emoji)
        : await api.addReaction(groupId, entityType, entityId, emoji);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      setDetail((prev) => {
        if (!prev) {
          return prev;
        }
        if (entityType === 'expense') {
          return { ...prev, reactions: res.reactions };
        }
        return {
          ...prev,
          comments: prev.comments.map((c) =>
            c.id === entityId ? { ...c, reactions: res.reactions } : c,
          ),
        };
      });
      onMutated();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to update reaction.',
        );
      }
    }
  };

  const refreshDetail = async () => {
    const keyAtStart = contextKey;
    const seq = ++refreshSeqRef.current;
    try {
      const refreshed = await api.getExpense(groupId, expenseId);
      if (activeKeyRef.current === keyAtStart && refreshSeqRef.current === seq) {
        setDetail(refreshed);
      }
    } catch (err) {
      if (activeKeyRef.current === keyAtStart && refreshSeqRef.current === seq) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to refresh expense details.',
        );
      }
    }
  };

  const handleConfirmRefund = async (refundId: string) => {
    if (mutatingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    try {
      await api.updateRefund(groupId, refundId, { status: 'confirmed' });
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to confirm refund.',
        );
      }
    } finally {
      mutatingRefundIdsRef.current.delete(refundId);
      if (activeKeyRef.current === keyAtStart) {
        setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
      }
    }
  };

  const handleDeleteRefund = async (refundId: string) => {
    if (mutatingRefundIdsRef.current.has(refundId)) {
      return;
    }
    const keyAtStart = contextKey;
    mutatingRefundIdsRef.current.add(refundId);
    setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
    setActionError('');
    try {
      await api.deleteRefund(groupId, refundId);
      if (activeKeyRef.current !== keyAtStart) {
        return;
      }
      onMutated();
      await refreshDetail();
    } catch (err) {
      if (activeKeyRef.current === keyAtStart) {
        setActionError(
          err instanceof Error ? err.message : 'Failed to delete refund.',
        );
      }
    } finally {
      mutatingRefundIdsRef.current.delete(refundId);
      if (activeKeyRef.current === keyAtStart) {
        setMutatingRefundIds(new Set(mutatingRefundIdsRef.current));
      }
    }
  };

  if (loading) {
    return (
      <section className="card detail-card">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
        <p className="muted">Loading expense details…</p>
      </section>
    );
  }

  if (loadError || !detail) {
    return (
      <section className="card detail-card">
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
        <div className="alert alert-danger" role="alert">
          {loadError || 'Expense not found.'}
        </div>
      </section>
    );
  }

  const isDeleted = Boolean(detail.deleted_at);
  const hasFullRefund = detail.refunds.some((r) => r.mode === 'full');
  const totalRefundedMinor = detail.refunds.reduce((sum, r) => sum + r.amount_minor, 0);
  const isFullyRefunded =
    hasFullRefund || (detail.amount_minor > 0 && totalRefundedMinor >= detail.amount_minor);
  const metadataEntries = Object.entries(detail.metadata);
  const isItemized = editSplit.mode === 'itemized';
  const itemizedTotal = isItemized ? computeItemizedGrandTotalMinor(editSplit) : null;
  const editAmountMinor = isItemized ? null : parseDecimalToMinor(editDollars);
  const memberNameById = Object.fromEntries(members.map((m) => [m.id, m.name]));
  const refundableById = Object.fromEntries(
    detail.refundable_items.map((ri) => [ri.expense_item_id, ri]),
  );
  const anyItemRefunded = detail.refundable_items.some((ri) => ri.refunded_quantity > 0);

  const categoryList = groupCategories.length > 0 ? groupCategories : ['Other'];
  const isArchivedCategory =
    Boolean(detail.category) &&
    !categoryList.some((c) => c.toLowerCase() === detail.category.toLowerCase());

  return (
    <div className="stack-md">
      <div>
        <button type="button" className="btn btn-sm" onClick={onBack}>
          ← {backLabel}
        </button>
      </div>

      <article className="card detail-card">
        <header className="detail-header">
          <div style={{ minInlineSize: 0, flex: '1 1 16rem' }}>
            {(() => {
              const titleParts = splitExpenseDisplay(detail.payee, detail.description);
              return (
                <>
                  {titleParts.secondary && (
                    <div className="detail-payee">{titleParts.secondary}</div>
                  )}
                  <div className="flex-wrap">
                    <h2 className="detail-title">
                      {detail.icon ? `${detail.icon} ` : ''}
                      {titleParts.primary}
                    </h2>
                    {isDeleted && <span className="badge badge-danger">Deleted</span>}
                    {detail.category && (
                      <span className="badge badge-category">{detail.category}</span>
                    )}
                    {detail.tags.map((t) => (
                      <span key={t} className="badge">
                        #{t}
                      </span>
                    ))}
                  </div>
                </>
              );
            })()}
            <p className="card-meta" style={{ margin: '0.35rem 0 0' }}>
              {formatShortDate(detail.expense_date)} ·{' '}
              <span className="avatar-inline-meta">
                <UserAvatar
                  size="sm"
                  user={
                    members.find((m) => m.id === detail.paid_by_user_id) ?? {
                      id: detail.paid_by_user_id,
                      name: detail.paid_by_name || 'Member',
                    }
                  }
                />
                <span>
                  {detail.paid_by_user_id === currentUserId
                    ? 'You paid'
                    : `${detail.paid_by_name} paid`}
                </span>
              </span>{' '}
              · {detail.split_mode}
              {detail.latest_snapshot
                ? ` · Settled in ${detail.latest_snapshot.checkpoint_label} (${formatShortDate(
                    detail.latest_snapshot.checkpoint_settled_date,
                  )})`
                : ' · Open (unsettled)'}
            </p>
            {metadataEntries.length > 0 && (
              <dl className="metadata-list" aria-label="Expense metadata">
                {metadataEntries
                  .slice()
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([k, v]) => (
                    <div key={k} className="metadata-pill">
                      <dt className="metadata-pill-key mono">{k}</dt>
                      <dd className="metadata-pill-val">{v}</dd>
                    </div>
                  ))}
              </dl>
            )}
            {(() => {
              const linkedRuleId = detail.recurring_rule_id ?? '';
              const linkedRule = linkedRuleId
                ? recurringRules.find((r) => r.id === linkedRuleId)
                : undefined;
              const linkedRuleTitle = linkedRule
                ? formatExpenseTitle(linkedRule.payee, linkedRule.description)
                : 'Recurring rule';
              const showLinkBar = Boolean(linkedRuleId) || (!isDeleted && recurringRules.length > 0);
              if (!showLinkBar) {
                return null;
              }
              const handleLinkRule = async () => {
                const targetId = selectedRuleId || recurringRules[0]?.id;
                if (!targetId || mutatingRecurringLink) {
                  return;
                }
                const keyAtStart = contextKey;
                setActionError('');
                setMutatingRecurringLink(true);
                try {
                  const res = await api.attachExpenseToRecurring(groupId, targetId, detail.id);
                  if (activeKeyRef.current !== keyAtStart) {
                    return;
                  }
                  setDetail(res.expense);
                  setRecurringPickerOpen(false);
                  onMutated();
                } catch (err) {
                  if (activeKeyRef.current !== keyAtStart) {
                    return;
                  }
                  setActionError(
                    err instanceof Error ? err.message : 'Failed to link expense to recurring bill.',
                  );
                } finally {
                  if (activeKeyRef.current === keyAtStart) {
                    setMutatingRecurringLink(false);
                  }
                }
              };
              const handleUnlinkRule = async () => {
                if (!linkedRuleId || mutatingRecurringLink) {
                  return;
                }
                const keyAtStart = contextKey;
                setActionError('');
                setMutatingRecurringLink(true);
                try {
                  const res = await api.detachExpenseFromRecurring(groupId, linkedRuleId, detail.id);
                  if (activeKeyRef.current !== keyAtStart) {
                    return;
                  }
                  setDetail(res.expense);
                  setRecurringPickerOpen(false);
                  onMutated();
                } catch (err) {
                  if (activeKeyRef.current !== keyAtStart) {
                    return;
                  }
                  setActionError(
                    err instanceof Error ? err.message : 'Failed to unlink expense from recurring bill.',
                  );
                } finally {
                  if (activeKeyRef.current === keyAtStart) {
                    setMutatingRecurringLink(false);
                  }
                }
              };
              return (
                <div className="item-recurring-bar">
                  {linkedRuleId && !recurringPickerOpen ? (
                    <>
                      {onOpenRecurring ? (
                        <button
                          type="button"
                          className="chip item-recurring-pill"
                          onClick={() => onOpenRecurring(linkedRuleId)}
                        >
                          <span aria-hidden="true">🔁</span> Recurring: {linkedRuleTitle}
                        </button>
                      ) : (
                        <span className="badge badge-accent">
                          <span aria-hidden="true">🔁</span> Recurring: {linkedRuleTitle}
                        </span>
                      )}
                      {!isDeleted && recurringRules.length > 0 && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          disabled={mutatingRecurringLink}
                          onClick={() => {
                            setSelectedRuleId(linkedRuleId);
                            setRecurringPickerOpen(true);
                          }}
                        >
                          Change
                        </button>
                      )}
                      {!isDeleted && (
                        <button
                          type="button"
                          className="btn btn-ghost btn-sm"
                          disabled={mutatingRecurringLink}
                          onClick={() => void handleUnlinkRule()}
                        >
                          {mutatingRecurringLink ? 'Unlinking…' : 'Unlink'}
                        </button>
                      )}
                    </>
                  ) : !linkedRuleId && !recurringPickerOpen ? (
                    <button
                      type="button"
                      className="btn btn-ghost btn-sm"
                      onClick={() => {
                        setSelectedRuleId(recurringRules[0]?.id ?? '');
                        setRecurringPickerOpen(true);
                      }}
                    >
                      <span aria-hidden="true">🔁</span> Link to recurring bill
                    </button>
                  ) : (
                    <div className="item-recurring-picker">
                      <label htmlFor="item-recurring-select" className="visually-hidden">
                        Select recurring bill
                      </label>
                      <select
                        id="item-recurring-select"
                        className="input input-compact"
                        value={selectedRuleId || recurringRules[0]?.id || ''}
                        onChange={(e) => setSelectedRuleId(e.target.value)}
                      >
                        {recurringRules.map((r) => (
                          <option key={r.id} value={r.id}>
                            {formatExpenseTitle(r.payee, r.description)} ({formatMinor(r.amount_minor)})
                            {!r.active ? ' [Stopped]' : ''}
                          </option>
                        ))}
                      </select>
                      <button
                        type="button"
                        className="btn btn-primary btn-sm"
                        disabled={mutatingRecurringLink}
                        onClick={() => void handleLinkRule()}
                      >
                        {mutatingRecurringLink ? 'Linking…' : 'Link'}
                      </button>
                      <button
                        type="button"
                        className="btn btn-sm"
                        disabled={mutatingRecurringLink}
                        onClick={() => setRecurringPickerOpen(false)}
                      >
                        Cancel
                      </button>
                    </div>
                  )}
                </div>
              );
            })()}
          </div>

          <div className="detail-amount-block">
            <div className="detail-total tabular">
              {formatMinor(detail.amount_minor)}
            </div>
            <div className="card-meta tabular">
              {detail.splits
                .map((s) => `${s.user_name} ${formatMinor(s.owed_minor)}`)
                .join(' · ')}
            </div>
            {detail.latest_snapshot && (
              <div className="card-meta tabular">
                Settled baseline: {formatMinor(detail.latest_snapshot.total_minor)}
              </div>
            )}

            {!isEditing && (
              <div className="detail-actions">
                {!isDeleted && !isFullyRefunded && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => setAddRefundOpen(true)}
                  >
                    Add Refund
                  </button>
                )}
                {!isDeleted && (
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={startEdit}
                  >
                    Edit
                  </button>
                )}
                <button
                  type="button"
                  className={`btn btn-sm ${isDeleted ? 'btn-primary' : 'btn-danger'}`}
                  disabled={mutatingDelete}
                  onClick={handleDeleteOrRestore}
                >
                  {mutatingDelete
                    ? 'Working…'
                    : isDeleted
                      ? 'Restore'
                      : 'Delete'}
                </button>
              </div>
            )}
          </div>
        </header>

        {actionError && (
          <div className="alert alert-danger" role="alert">
            {actionError}
          </div>
        )}

        {isEditing && (
          <form className="edit-panel" onSubmit={handleSaveEdit}>
            <div className="flex-between">
              <strong style={{ fontSize: '0.875rem' }}>
                Edit Expense, Payer &amp; Split
              </strong>
              {detail.latest_snapshot && (
                <div className="flex-wrap">
                  <button
                    type="button"
                    className="btn btn-sm"
                    onClick={() => {
                      const snap = detail.latest_snapshot!;
                      const snapSplits = snap.splits ?? {};
                      setEditDollars(minorToInputValue(snap.total_minor));
                      setEditPaidBy(snap.paid_by_user_id);
                      setEditSplit(
                        createInitialSplitDraft(members, 'exact', {
                          exacts: snapSplits,
                          amountMinor: snap.total_minor,
                        }),
                      );
                    }}
                  >
                    Revert {formatMinor(detail.latest_snapshot.total_minor)}
                  </button>
                </div>
              )}
            </div>

            <div className="form-row-2">
              <div className="field">
                <label htmlFor="edit-payee">Payee (optional)</label>
                <input
                  ref={editPayeeRef}
                  id="edit-payee"
                  type="text"
                  className="input"
                  maxLength={120}
                  aria-invalid={editMissingName ? 'true' : 'false'}
                  placeholder="e.g. Target, Blue Bottle"
                  value={editPayee}
                  onChange={(e) => {
                    const next = e.target.value;
                    setEditPayee(next);
                    if (next.trim() || editDesc.trim()) {
                      setEditMissingName(false);
                      if (actionError === 'Enter a payee, a description, or both.') {
                        setActionError('');
                      }
                    }
                  }}
                />
              </div>
              <div className="field">
                <label htmlFor="edit-desc">Description (optional)</label>
                <input
                  id="edit-desc"
                  type="text"
                  className="input"
                  maxLength={200}
                  aria-invalid={editMissingName ? 'true' : 'false'}
                  placeholder="e.g. Ibuprofen & bandages"
                  value={editDesc}
                  onChange={(e) => {
                    const next = e.target.value;
                    setEditDesc(next);
                    if (editPayee.trim() || next.trim()) {
                      setEditMissingName(false);
                      if (actionError === 'Enter a payee, a description, or both.') {
                        setActionError('');
                      }
                    }
                  }}
                />
              </div>
            </div>
            <p className="hint" style={{ marginTop: '-0.5rem' }}>
              Enter a payee, a description, or both.
            </p>
            <div className="field">
              <label htmlFor="edit-date">Date</label>
              <input
                id="edit-date"
                type="date"
                className="input"
                required
                aria-invalid="false"
                data-error="edit-date-err"
                value={editDate}
                onChange={(e) => setEditDate(e.target.value)}
              />
              <div id="edit-date-err" className="error-msg">
                Please pick a valid date.
              </div>
            </div>

            <div className="form-row-2">
              <div className="field">
                <label htmlFor="edit-amount">
                  {isItemized ? 'Computed Total ($)' : 'Total ($)'}
                </label>
                <input
                  id="edit-amount"
                  type="number"
                  step="0.01"
                  min="0.01"
                  className="input mono tabular"
                  required={!isItemized}
                  disabled={isItemized}
                  aria-invalid="false"
                  data-error="edit-amount-err"
                  value={
                    isItemized
                      ? itemizedTotal !== null
                        ? minorToInputValue(itemizedTotal)
                        : ''
                      : editDollars
                  }
                  onChange={(e) => setEditDollars(e.target.value)}
                />
                <div id="edit-amount-err" className="error-msg">
                  Enter a dollar amount greater than $0.00.
                </div>
              </div>
              <div className="field">
                <label htmlFor="edit-paid-by">Paid by</label>
                <select
                  id="edit-paid-by"
                  className="input"
                  aria-invalid="false"
                  value={editPaidBy}
                  onChange={(e) => setEditPaidBy(e.target.value)}
                >
                  {members.map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name}
                      {m.id === currentUserId ? ' (You)' : ''}
                    </option>
                  ))}
                </select>
              </div>
            </div>

            <div className="form-row-2">
              <div className="field">
                <label htmlFor="edit-category">Category</label>
                <select
                  id="edit-category"
                  name="category"
                  className="input"
                  aria-invalid="false"
                  value={editCategory}
                  onChange={(e) => setEditCategory(e.target.value)}
                >
                  {isArchivedCategory && (
                    <option value={detail.category}>
                      {detail.category} (archived)
                    </option>
                  )}
                  {categoryList.map((cat) => (
                    <option key={cat} value={cat}>
                      {cat}
                    </option>
                  ))}
                </select>
              </div>

              <div className="field">
                <TagsAutocompleteInput
                  id="edit-tags"
                  label="Tags (comma-separated)"
                  value={editTags}
                  availableTags={suggestedTags}
                  placeholder="groceries, dining"
                  disabled={saving}
                  onChange={setEditTags}
                />
              </div>
            </div>

            <MetadataPairsEditor
              pairs={editMetadataPairs}
              onChange={setEditMetadataPairs}
              existingKeys={suggestedMetadataKeys}
              idPrefix="edit-meta"
              disabled={saving}
            />

            <SplitEditor
              members={members}
              draft={editSplit}
              onChange={setEditSplit}
              amountMinor={editAmountMinor}
              idPrefix="edit-split"
            />

            {previewNote && (
              <div className="preview-box alert-warn">{previewNote}</div>
            )}

            {preview && !previewNote && (
              <div
                className={`preview-box ${
                  preview.caller_preview?.creates_or_updates_adjustment
                    ? 'preview-box-warn'
                    : preview.caller_preview?.removes_existing_adjustment
                      ? 'preview-box-ok'
                      : ''
                }`}
              >
                {preview.caller_preview?.creates_or_updates_adjustment ? (
                  <>
                    <strong>
                      Post-settlement impact ({preview.caller_preview.baseline_checkpoint_label}{' '}
                      · {formatShortDate(preview.caller_preview.baseline_settled_date)} stays
                      locked):
                    </strong>
                    <span className="tabular">
                      Already settled{' '}
                      <strong>
                        {formatMinor(preview.caller_preview.already_settled_total_minor)}
                      </strong>{' '}
                      → Updated to{' '}
                      <strong>{formatMinor(preview.caller_preview.updated_total_minor)}</strong>{' '}
                      → Will settle next{' '}
                      <strong
                        className={
                          preview.caller_preview.will_settle_next_delta_minor >= 0
                            ? 'tone-pos'
                            : 'tone-neg'
                        }
                      >
                        {formatSignedMinor(
                          preview.caller_preview.will_settle_next_delta_minor,
                        )}
                      </strong>
                    </span>
                  </>
                ) : preview.caller_preview?.removes_existing_adjustment ? (
                  <strong className="tone-pos">
                    Matches settled baseline — saving will remove the open Adjustment card.
                  </strong>
                ) : (
                  <span className="muted">
                    Unsettled expense — updates directly in place above your settlement line.
                  </span>
                )}
                <span className="muted tabular">
                  New shares:{' '}
                  {preview.updated_splits
                    .map((s) => `${s.user_name} ${formatMinor(s.owed_minor)}`)
                    .join(' · ')}
                </span>
              </div>
            )}

            <div className="form-actions">
              <button
                type="button"
                className="btn btn-sm"
                onClick={() => setIsEditing(false)}
              >
                Cancel
              </button>
              <button
                type="submit"
                className="btn btn-primary btn-sm"
                disabled={saving}
              >
                {saving ? 'Saving…' : 'Save Changes'}
              </button>
            </div>
          </form>
        )}

        {(() => {
          const previewUrl = receiptPreviewUrl(detail.receipt_uri);
          if (!previewUrl) {
            return null;
          }
          return (
            <section className="detail-receipt-section" aria-labelledby="detail-receipt-heading">
              <div className="flex-between">
                <h3 id="detail-receipt-heading" className="history-heading">
                  Receipt Photo
                </h3>
                {!receiptImgError && !isDeleted && (
                  <a
                    href={previewUrl}
                    target="_blank"
                    rel="noopener noreferrer"
                    className="hint"
                  >
                    Open full image ↗
                  </a>
                )}
              </div>
              {receiptImgError || isDeleted ? (
                <div className="alert" role="status">
                  Receipt image unavailable{isDeleted ? ' (expense is deleted).' : '.'}
                </div>
              ) : (
                <div className="detail-receipt-row">
                  <button
                    type="button"
                    className="detail-receipt-thumb-btn"
                    aria-label={`View full receipt photo for ${formatExpenseTitle(detail.payee, detail.description)}`}
                    onClick={() => setReceiptModalOpen(true)}
                  >
                    <img
                      src={previewUrl}
                      alt={`Receipt photo for ${formatExpenseTitle(detail.payee, detail.description)}`}
                      className="detail-receipt-thumb"
                      onError={() => setReceiptImgError(true)}
                    />
                  </button>
                  <span className="hint">
                    Click thumbnail to inspect full receipt photo.
                  </span>
                </div>
              )}
            </section>
          );
        })()}

        {detail.items.length > 0 && (
          <div>
            <h3 className="history-heading" style={{ marginBottom: '0.4rem' }}>
              Line Items
            </h3>
            <table className="itemized-table">
              <thead>
                <tr>
                  <th>Item</th>
                  <th>{detail.split_mode === 'itemized' ? 'Assigned' : 'Split'}</th>
                  <th className="num">Qty</th>
                  <th className="num">Total</th>
                </tr>
              </thead>
              <tbody>
                {detail.items.map((it, idx) => {
                  const refInfo = it.id ? refundableById[it.id] : undefined;
                  const splitLabel =
                    detail.split_mode === 'itemized' && it.assigned_user_ids.length > 0
                      ? it.assigned_user_ids
                          .map((id) => memberNameById[id] ?? id)
                          .join(', ')
                      : `Split via group rule (${detail.split_mode})`;
                  return (
                    <tr key={it.id ?? idx}>
                      <td>
                        <div>{it.name}</div>
                        {refInfo && (anyItemRefunded || detail.refunds.length > 0) && (
                          <div style={{ marginTop: '0.2rem' }}>
                            {refInfo.remaining_quantity === 0 ? (
                              <span className="badge badge-ok">
                                Refunded (0 remaining)
                              </span>
                            ) : refInfo.refunded_quantity > 0 ? (
                              <span className="badge badge-warn">
                                {refInfo.remaining_quantity} of {refInfo.quantity} remaining
                              </span>
                            ) : (
                              <span className="hint">
                                {refInfo.remaining_quantity} of {refInfo.quantity} remaining
                              </span>
                            )}
                          </div>
                        )}
                      </td>
                      <td className="muted">{splitLabel}</td>
                      <td className="num">{it.quantity}</td>
                      <td className="num">{formatMinor(it.amount_minor)}</td>
                    </tr>
                  );
                })}
                {detail.tax_minor > 0 && (
                  <tr>
                    <td colSpan={3} className="muted">
                      {detail.split_mode === 'itemized'
                        ? 'Tax (allocated proportionally)'
                        : 'Tax (on receipt)'}
                    </td>
                    <td className="num">{formatMinor(detail.tax_minor)}</td>
                  </tr>
                )}
                {detail.tip_minor > 0 && (
                  <tr>
                    <td colSpan={3} className="muted">
                      {detail.split_mode === 'itemized'
                        ? 'Tip (allocated proportionally)'
                        : 'Tip (on receipt)'}
                    </td>
                    <td className="num">{formatMinor(detail.tip_minor)}</td>
                  </tr>
                )}
              </tbody>
            </table>
          </div>
        )}

        {detail.refunds.length > 0 && (
          <section className="stack-sm" aria-labelledby="linked-refunds-heading">
            <h3 id="linked-refunds-heading" className="history-heading">
              Linked Refunds ({detail.refunds.length})
            </h3>
            <div className="stack-sm">
              {detail.refunds.map((ref) => {
                const isPending = ref.status === 'pending';
                const creditList = Object.entries(ref.credited_by_user)
                  .filter(([, c]) => c > 0)
                  .sort(([a], [b]) => a.localeCompare(b))
                  .map(([uid, c]) => `${memberNameById[uid] ?? uid} ${formatMinor(c)}`);

                return (
                  <div
                    key={ref.id}
                    className={`refund-detail-card ${
                      isPending ? 'refund-detail-pending' : 'refund-detail-confirmed'
                    }`}
                  >
                    <div className="card-main">
                      <div className="card-left">
                        <div className="card-title-row">
                          <span>
                            ↩ {formatRefundTitle(ref.description, formatExpenseTitle(detail.payee, detail.description))}
                          </span>
                          <span
                            className={`badge ${isPending ? 'badge-warn' : 'badge-ok'}`}
                          >
                            {isPending ? 'Pending credit' : 'Confirmed'}
                          </span>
                          <span className="badge">{ref.mode}</span>
                          {ref.is_settled && <span className="badge">Settled</span>}
                        </div>
                        <div className="card-meta">
                          {formatShortDate(ref.refund_date)} · Received by{' '}
                          {ref.received_by_user_id === currentUserId
                            ? 'you'
                            : ref.received_by_name ||
                              memberNameById[ref.received_by_user_id] ||
                              'Member'}
                          {ref.note ? ` · ${ref.note}` : ''}
                        </div>
                        {ref.refunded_items.length > 0 && (
                          <div className="card-meta tabular">
                            Items:{' '}
                            {ref.refunded_items
                              .map(
                                (ri) =>
                                  `${ri.quantity}× ${ri.name || 'Item'} (${formatMinor(ri.amount_minor)})`,
                              )
                              .join(', ')}
                          </div>
                        )}
                        {creditList.length > 0 && (
                          <div className="card-meta tabular">
                            Credited: {creditList.join(' · ')}
                          </div>
                        )}
                      </div>

                      <div className="card-right">
                        <div
                          className={`card-amount tabular ${
                            isPending ? 'tone-warn' : 'tone-pos'
                          }`}
                        >
                          -{formatMinor(ref.amount_minor)}
                        </div>
                        <div
                          className={`card-net tabular ${
                            isPending
                              ? 'muted'
                              : ref.user_net_minor > 0
                                ? 'tone-pos'
                                : ref.user_net_minor < 0
                                  ? 'tone-neg'
                                  : 'muted'
                          }`}
                        >
                          {isPending
                            ? '$0.00 impact'
                            : `You: ${formatSignedMinor(ref.user_net_minor)}`}
                        </div>
                      </div>
                    </div>

                    {!ref.is_settled && (
                      <div className="refund-detail-actions">
                        {isPending && (
                          <button
                            type="button"
                            className="btn btn-primary btn-sm"
                            disabled={mutatingRefundIds.has(ref.id)}
                            onClick={() => handleConfirmRefund(ref.id)}
                          >
                            {mutatingRefundIds.has(ref.id)
                              ? 'Working…'
                              : 'Confirm credit'}
                          </button>
                        )}
                        <button
                          type="button"
                          className="btn btn-danger btn-sm"
                          disabled={mutatingRefundIds.has(ref.id)}
                          onClick={() => handleDeleteRefund(ref.id)}
                        >
                          Delete
                        </button>
                      </div>
                    )}
                  </div>
                );
              })}
            </div>
          </section>
        )}

        <div className="flex-wrap">
          <span className="hint" style={{ fontWeight: 650 }}>
            Reactions:
          </span>
          <EmojiReactions
            reactions={detail.reactions}
            allowAdd
            onToggle={(emoji, reacted) =>
              handleToggleReaction('expense', detail.id, emoji, reacted)
            }
          />
        </div>

        {/* Comment composer directly above Complete Item History */}
        <form className="comment-composer" onSubmit={handlePostComment}>
          <label htmlFor="detail-comment-input" className="visually-hidden">
            Write a comment
          </label>
          <input
            id="detail-comment-input"
            type="text"
            className="input"
            placeholder={`Write a comment as ${currentUserName}…`}
            value={commentText}
            maxLength={2000}
            aria-invalid="false"
            onChange={(e) => setCommentText(e.target.value)}
          />
          <button
            type="submit"
            className="btn btn-primary"
            disabled={postingComment || !commentText.trim()}
          >
            {postingComment ? 'Posting…' : 'Post'}
          </button>
        </form>

        <section className="stack-sm" aria-labelledby="item-history-heading">
          <h3 id="item-history-heading" className="history-heading">
            Complete Item History
          </h3>
          <ol className="history-list">
            {detail.history.map((h) => {
              const matchingComment =
                h.event === 'comment'
                  ? detail.comments.find(
                      (c) =>
                        c.id === h.id ||
                        (c.body === h.detail && c.created_at === h.created_at),
                    )
                  : undefined;
              const toneClass =
                h.event === 'settled' ||
                h.event === 'refund_confirmed' ||
                h.event === 'refund_restored'
                  ? 'tone-pos'
                  : h.event === 'edited' ||
                      h.event === 'refund_created' ||
                      h.event === 'refund_updated'
                    ? 'tone-warn'
                    : h.event === 'deleted' || h.event === 'refund_deleted'
                      ? 'tone-neg'
                      : '';
              const cpSuffix =
                h.checkpoint_label && !h.summary.includes(h.checkpoint_label)
                  ? ` (${h.checkpoint_label})`
                  : '';
              const heading =
                h.event === 'comment'
                  ? `Comment by ${h.actor_name || 'Member'}`
                  : `${h.summary}${cpSuffix}`;
              const showDetail =
                Boolean(h.detail) && (h.event === 'comment' || h.detail !== h.summary);
              return (
                <li key={`${h.event}-${h.id}`} className="history-item">
                  <div className={`history-item-head ${toneClass}`}>
                    <span className="avatar-inline-meta">
                      <UserAvatar
                        size="sm"
                        user={
                          members.find((m) => m.id === h.actor_user_id) ?? {
                            id: h.actor_user_id || h.actor_name || 'member',
                            name: h.actor_name || 'Member',
                          }
                        }
                      />
                      <span>
                        {displayHistoryDate(h.event, h.summary, h.detail, h.created_at)} ·{' '}
                        {heading}
                      </span>
                    </span>
                  </div>
                  {showDetail && (
                    <div className="history-item-detail">{h.detail}</div>
                  )}
                  {matchingComment && (
                    <div style={{ marginTop: '0.25rem' }}>
                      <EmojiReactions
                        reactions={matchingComment.reactions}
                        allowAdd
                        onToggle={(emoji, reacted) =>
                          handleToggleReaction(
                            'comment',
                            matchingComment.id,
                            emoji,
                            reacted,
                          )
                        }
                      />
                    </div>
                  )}
                </li>
              );
            })}
          </ol>
        </section>
      </article>

      <AddRefundDialog
        open={addRefundOpen}
        onClose={() => setAddRefundOpen(false)}
        groupId={groupId}
        expense={detail}
        members={members}
        currentUserId={currentUserId}
        onCreated={() => {
          setAddRefundOpen(false);
          onMutated();
          void refreshDetail();
        }}
      />

      {(() => {
        const previewUrl = receiptPreviewUrl(detail.receipt_uri);
        if (!previewUrl) {
          return null;
        }
        return (
          <ModalDialog
            open={receiptModalOpen && !receiptImgError && !isDeleted}
            onClose={() => setReceiptModalOpen(false)}
            title="Receipt Photo"
            subtitle={formatExpenseTitle(detail.payee, detail.description)}
            xl
          >
            <div className="form-stack">
              <img
                src={previewUrl}
                alt={`Full receipt photo for ${formatExpenseTitle(detail.payee, detail.description)}`}
                className="detail-receipt-full-img"
                onError={() => {
                  setReceiptImgError(true);
                  setReceiptModalOpen(false);
                }}
              />
              <div className="form-actions">
                <a
                  href={previewUrl}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="btn"
                >
                  Open in new tab ↗
                </a>
                <button
                  type="button"
                  className="btn btn-primary"
                  onClick={() => setReceiptModalOpen(false)}
                >
                  Done
                </button>
              </div>
            </div>
          </ModalDialog>
        );
      })()}
    </div>
  );
}
