import { useEffect, useId, useMemo, useState, type FormEvent } from 'react';
import {
  api,
  type BulkUpdateExpensesInput,
  type BulkUpdateExpensesResult,
  type RecurringRuleDTO,
} from '../../api/client';
import { formatExpenseTitle } from '../../lib/expenseLabel';
import { DiscardChangesDialog } from '../ui/ConfirmDialog';
import {
  compileMetadataDraft,
  MAX_METADATA_ENTRIES,
  MetadataPairsEditor,
  type MetadataPairRow,
} from './MetadataPairsEditor';
import { ModalDialog } from '../ui/ModalDialog';
import { parseTagsText, TagsAutocompleteInput } from './TagsAutocompleteInput';

const MAX_TAGS_PER_EXPENSE = 20;
const MAX_TAG_BYTES = 64;
const utf8Encoder = new TextEncoder();

function tagByteLength(s: string): number {
  return utf8Encoder.encode(s).length;
}

type TagMode = 'unchanged' | 'add' | 'remove' | 'replace';
type RecurringMode = 'unchanged' | 'link' | 'unlink';

interface BulkEditDialogProps {
  open: boolean;
  onClose: () => void;
  groupId: string;
  selectedExpenseIds: string[];
  settledCount: number;
  availableCategories: string[];
  availableTags: string[];
  existingMetadataKeys: string[];
  recurringRules: RecurringRuleDTO[];
  onApplied: (result: BulkUpdateExpensesResult) => void;
}

function parseMetadataKeyList(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const part of raw.split(',')) {
    const k = part.trim();
    if (!k || seen.has(k)) {
      continue;
    }
    seen.add(k);
    out.push(k);
  }
  return out;
}

function normalizeTagForPreview(raw: string): string[] {
  const seen = new Set<string>();
  const out: string[] = [];
  for (const token of parseTagsText(raw)) {
    const norm = token.trim().replace(/\s+/g, '-');
    if (!norm || seen.has(norm)) {
      continue;
    }
    seen.add(norm);
    out.push(norm);
  }
  return out;
}

export function BulkEditDialog({
  open,
  onClose,
  groupId,
  selectedExpenseIds,
  settledCount,
  availableCategories,
  availableTags,
  existingMetadataKeys,
  recurringRules,
  onApplied,
}: BulkEditDialogProps) {
  const idPrefix = useId();
  const [category, setCategory] = useState('');
  const [tagMode, setTagMode] = useState<TagMode>('unchanged');
  const [tagsInput, setTagsInput] = useState('');
  const [editMetadata, setEditMetadata] = useState(false);
  const [metadataPairs, setMetadataPairs] = useState<MetadataPairRow[]>([]);
  const [metadataRemoveInput, setMetadataRemoveInput] = useState('');
  const [recurringMode, setRecurringMode] = useState<RecurringMode>('unchanged');
  const [recurringRuleId, setRecurringRuleId] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState('');
  const [confirmDiscardOpen, setConfirmDiscardOpen] = useState(false);

  useEffect(() => {
    if (open) {
      setCategory('');
      setTagMode('unchanged');
      setTagsInput('');
      setEditMetadata(false);
      setMetadataPairs([]);
      setMetadataRemoveInput('');
      setRecurringMode('unchanged');
      setRecurringRuleId('');
      setSubmitting(false);
      setError('');
      setConfirmDiscardOpen(false);
    }
  }, [open]);

  const isDirty =
    category !== '' || tagMode !== 'unchanged' || editMetadata || recurringMode !== 'unchanged';

  const requestClose = () => {
    if (submitting) {
      return;
    }
    if (isDirty) {
      setConfirmDiscardOpen(true);
      return;
    }
    onClose();
  };

  const sortedRules = useMemo(() => {
    return [...recurringRules].sort((a, b) => {
      if (a.active !== b.active) {
        return a.active ? -1 : 1;
      }
      return formatExpenseTitle(a.payee, a.description).localeCompare(
        formatExpenseTitle(b.payee, b.description),
        undefined,
        { sensitivity: 'base' },
      );
    });
  }, [recurringRules]);

  const compiledMeta = useMemo(() => compileMetadataDraft(metadataPairs), [metadataPairs]);
  const parsedTags = useMemo(() => normalizeTagForPreview(tagsInput), [tagsInput]);
  const parsedMetaRemoveKeys = useMemo(
    () => parseMetadataKeyList(metadataRemoveInput),
    [metadataRemoveInput],
  );

  const overlappingMetaKeys = useMemo(() => {
    if (!editMetadata || !compiledMeta.metadata || parsedMetaRemoveKeys.length === 0) {
      return [];
    }
    const setKeySet = new Set(Object.keys(compiledMeta.metadata));
    return parsedMetaRemoveKeys.filter((k) => setKeySet.has(k)).sort();
  }, [editMetadata, compiledMeta.metadata, parsedMetaRemoveKeys]);

  const selectedRule = useMemo(
    () => sortedRules.find((r) => r.id === recurringRuleId) ?? null,
    [sortedRules, recurringRuleId],
  );

  // Strip tags that duplicate the chosen category to match server normalization.
  const effectiveTagsForPreview = useMemo(() => {
    if (tagMode === 'unchanged' || tagMode === 'remove' || !category) {
      return parsedTags;
    }
    const catNorm = category.trim().toLowerCase().replace(/\s+/g, '-');
    return parsedTags.filter((t) => t !== catNorm);
  }, [tagMode, category, parsedTags]);

  const tagValidationError = useMemo(() => {
    if (tagMode === 'unchanged') {
      return '';
    }
    const checkTags = tagMode === 'remove' ? parsedTags : effectiveTagsForPreview;
    if (checkTags.length > MAX_TAGS_PER_EXPENSE) {
      return `At most ${MAX_TAGS_PER_EXPENSE} tags are allowed per expense.`;
    }
    const tooLong = checkTags.find((t) => tagByteLength(t) > MAX_TAG_BYTES);
    if (tooLong) {
      return `Tag "${tooLong}" exceeds the ${MAX_TAG_BYTES}-byte limit.`;
    }
    return '';
  }, [tagMode, parsedTags, effectiveTagsForPreview]);

  const metaRemoveValidationError = useMemo(() => {
    if (!editMetadata) {
      return '';
    }
    if (parsedMetaRemoveKeys.length > MAX_METADATA_ENTRIES) {
      return `You can remove at most ${MAX_METADATA_ENTRIES} metadata keys at once.`;
    }
    if (overlappingMetaKeys.length > 0) {
      return `Metadata keys cannot be both set and removed: ${overlappingMetaKeys.join(', ')}.`;
    }
    return '';
  }, [editMetadata, parsedMetaRemoveKeys.length, overlappingMetaKeys]);

  const previewItems = useMemo(() => {
    const items: string[] = [];
    if (category) {
      items.push(`Category → ${category}`);
    }
    if (tagMode === 'add' && effectiveTagsForPreview.length > 0) {
      items.push(`Add tags: ${effectiveTagsForPreview.map((t) => `#${t}`).join(', ')}`);
    } else if (tagMode === 'remove' && parsedTags.length > 0) {
      items.push(`Remove tags: ${parsedTags.map((t) => `#${t}`).join(', ')}`);
    } else if (tagMode === 'replace') {
      items.push(
        effectiveTagsForPreview.length === 0
          ? 'Replace tags: clear all tags'
          : `Replace tags with: ${effectiveTagsForPreview.map((t) => `#${t}`).join(', ')}`,
      );
    }
    if (editMetadata) {
      const setKeys = compiledMeta.metadata ? Object.keys(compiledMeta.metadata).sort() : [];
      if (setKeys.length > 0) {
        items.push(`Set metadata: ${setKeys.join(', ')}`);
      }
      if (parsedMetaRemoveKeys.length > 0) {
        items.push(`Remove metadata keys: ${parsedMetaRemoveKeys.join(', ')}`);
      }
    }
    if (recurringMode === 'link' && selectedRule) {
      items.push(
        `Link to recurring: ${formatExpenseTitle(selectedRule.payee, selectedRule.description)}`,
      );
    } else if (recurringMode === 'unlink') {
      items.push('Unlink from recurring bill');
    }
    return items;
  }, [
    category,
    tagMode,
    effectiveTagsForPreview,
    parsedTags,
    editMetadata,
    compiledMeta.metadata,
    parsedMetaRemoveKeys,
    recurringMode,
    selectedRule,
  ]);

  const hasValidChange = useMemo(() => {
    if (selectedExpenseIds.length === 0) {
      return false;
    }
    if (tagValidationError) {
      return false;
    }
    if (editMetadata && (compiledMeta.error || metaRemoveValidationError)) {
      return false;
    }
    if (recurringMode === 'link' && !recurringRuleId) {
      return false;
    }
    if (previewItems.length === 0) {
      return false;
    }
    return true;
  }, [
    selectedExpenseIds.length,
    tagValidationError,
    editMetadata,
    compiledMeta.error,
    metaRemoveValidationError,
    recurringMode,
    recurringRuleId,
    previewItems.length,
  ]);

  const handleToggleRemoveKeyChip = (key: string) => {
    const current = new Set(parsedMetaRemoveKeys);
    if (current.has(key)) {
      current.delete(key);
    } else {
      current.add(key);
    }
    setMetadataRemoveInput(Array.from(current).join(', '));
  };

  const handleSubmit = async (e: FormEvent) => {
    e.preventDefault();
    if (submitting) {
      return;
    }
    setError('');

    if (selectedExpenseIds.length === 0) {
      setError('Select at least one expense to edit.');
      return;
    }
    if (tagValidationError) {
      setError(tagValidationError);
      return;
    }
    if (editMetadata && compiledMeta.error) {
      setError(compiledMeta.error);
      return;
    }
    if (metaRemoveValidationError) {
      setError(metaRemoveValidationError);
      return;
    }
    if (tagMode === 'add' && parsedTags.length === 0) {
      setError('Enter at least one tag to add, or set Tags to Leave unchanged.');
      return;
    }
    if (tagMode === 'remove' && parsedTags.length === 0) {
      setError('Enter at least one tag to remove, or set Tags to Leave unchanged.');
      return;
    }
    if (recurringMode === 'link' && !recurringRuleId) {
      setError('Choose a recurring bill to link, or set Recurring bill to Leave unchanged.');
      return;
    }

    const payload: BulkUpdateExpensesInput = {
      expense_ids: selectedExpenseIds,
    };
    if (category) {
      payload.category = category;
    }
    if (tagMode === 'add' && effectiveTagsForPreview.length > 0) {
      payload.tags_add = effectiveTagsForPreview;
    } else if (tagMode === 'remove' && parsedTags.length > 0) {
      payload.tags_remove = parsedTags;
    } else if (tagMode === 'replace') {
      payload.tags_replace = effectiveTagsForPreview;
    }
    if (editMetadata) {
      if (compiledMeta.metadata && Object.keys(compiledMeta.metadata).length > 0) {
        payload.metadata_set = compiledMeta.metadata;
      }
      if (parsedMetaRemoveKeys.length > 0) {
        payload.metadata_remove = parsedMetaRemoveKeys;
      }
    }
    if (recurringMode === 'link') {
      payload.recurring_action = 'link';
      payload.recurring_rule_id = recurringRuleId;
    } else if (recurringMode === 'unlink') {
      payload.recurring_action = 'unlink';
    }

    const hasAnyField =
      payload.category !== undefined ||
      payload.tags_add !== undefined ||
      payload.tags_remove !== undefined ||
      payload.tags_replace !== undefined ||
      payload.metadata_set !== undefined ||
      payload.metadata_remove !== undefined ||
      payload.recurring_action !== undefined;
    if (!hasAnyField) {
      setError('Choose at least one field to update.');
      return;
    }

    setSubmitting(true);
    try {
      const result = await api.bulkUpdateExpenses(groupId, payload);
      onApplied(result);
      onClose();
    } catch (err) {
      setError(err instanceof Error ? err.message : 'Failed to bulk update selected expenses.');
      setSubmitting(false);
    }
  };

  const count = selectedExpenseIds.length;
  const catSelectId = `${idPrefix}-category`;
  const tagModeId = `${idPrefix}-tag-mode`;
  const tagsInputId = `${idPrefix}-tags-input`;
  const metaToggleId = `${idPrefix}-meta-toggle`;
  const metaRemoveId = `${idPrefix}-meta-remove`;
  const recModeId = `${idPrefix}-rec-mode`;
  const recRuleId = `${idPrefix}-rec-rule`;

  return (
    <>
      <ModalDialog
        open={open}
        dirty={isDirty}
        onCloseRequest={requestClose}
        onClose={onClose}
        disableClose={submitting}
        title="Bulk edit expenses"
        subtitle={`${count} selected ${count === 1 ? 'expense' : 'expenses'} · Non-financial fields only`}
        wide
      >
        <form className="stack-md bulk-edit-form" noValidate onSubmit={(e) => void handleSubmit(e)}>
          {settledCount > 0 && (
            <div className="bulk-settled-note" role="status">
              <strong>
                incl. {settledCount} settled {settledCount === 1 ? 'expense' : 'expenses'}
              </strong>{' '}
              — balances, splits, and settlement checkpoints are unaffected.
            </div>
          )}

          <p className="hint" style={{ margin: 0 }}>
            Leave any field unchanged to preserve each expense&apos;s existing value. Expenses with
            no actual changes are skipped automatically.
          </p>

          {/* Category */}
          <section className="bulk-edit-section" aria-label="Category">
            <div className="field">
              <label htmlFor={catSelectId}>Category</label>
              <select
                id={catSelectId}
                className="input"
                value={category}
                disabled={submitting}
                onChange={(e) => setCategory(e.target.value)}
              >
                <option value="">— Leave unchanged —</option>
                {availableCategories.map((cat) => (
                  <option key={cat} value={cat}>
                    {cat}
                  </option>
                ))}
              </select>
            </div>
          </section>

          {/* Tags */}
          <section className="bulk-edit-section" aria-label="Tags">
            <div className="field">
              <label htmlFor={tagModeId}>Tags</label>
              <select
                id={tagModeId}
                className="input"
                value={tagMode}
                disabled={submitting}
                onChange={(e) => {
                  setTagMode(e.target.value as TagMode);
                  setError('');
                }}
              >
                <option value="unchanged">— Leave unchanged —</option>
                <option value="add">Add tags (keep existing)</option>
                <option value="remove">Remove tags</option>
                <option value="replace">Replace all tags</option>
              </select>
            </div>

            {tagMode !== 'unchanged' && (
              <div className="bulk-edit-subpanel">
                <TagsAutocompleteInput
                  id={tagsInputId}
                  label={
                    tagMode === 'add'
                      ? 'Tags to add (comma-separated)'
                      : tagMode === 'remove'
                        ? 'Tags to remove (comma-separated)'
                        : 'Replacement tags (leave blank to clear all)'
                  }
                  value={tagsInput}
                  onChange={setTagsInput}
                  availableTags={availableTags}
                  placeholder="racing, trip, shared"
                  disabled={submitting}
                />
                {category && (tagMode === 'add' || tagMode === 'replace') && (
                  <p className="hint" style={{ margin: 0 }}>
                    Tags matching the selected category ({category}) are automatically deduplicated.
                  </p>
                )}
                {tagValidationError && (
                  <div className="metadata-error" role="alert">
                    {tagValidationError}
                  </div>
                )}
              </div>
            )}
          </section>

          {/* Metadata */}
          <section className="bulk-edit-section" aria-label="Metadata">
            <label className="bulk-edit-check-label" htmlFor={metaToggleId}>
              <input
                id={metaToggleId}
                type="checkbox"
                checked={editMetadata}
                disabled={submitting}
                onChange={(e) => {
                  setEditMetadata(e.target.checked);
                  setError('');
                }}
              />
              <span>Edit metadata (set or remove keys; untouched keys stay intact)</span>
            </label>

            {editMetadata && (
              <div className="bulk-edit-subpanel stack-sm">
                <MetadataPairsEditor
                  pairs={metadataPairs}
                  onChange={setMetadataPairs}
                  existingKeys={existingMetadataKeys}
                  idPrefix={`${idPrefix}-meta-set`}
                  label="Set / update metadata pairs"
                  helperText="Adds new keys or overwrites matching keys on selected expenses."
                  disabled={submitting}
                />

                <div className="field">
                  <label htmlFor={metaRemoveId}>Remove metadata keys (comma-separated)</label>
                  <input
                    id={metaRemoveId}
                    type="text"
                    className={`input input-compact mono${metaRemoveValidationError ? ' is-invalid' : ''}`}
                    placeholder="old_ref, temp_note"
                    autoComplete="off"
                    aria-invalid={metaRemoveValidationError ? 'true' : 'false'}
                    disabled={submitting}
                    value={metadataRemoveInput}
                    onChange={(e) => setMetadataRemoveInput(e.target.value)}
                  />
                  {metaRemoveValidationError && (
                    <div className="metadata-error" role="alert">
                      {metaRemoveValidationError}
                    </div>
                  )}
                  {existingMetadataKeys.length > 0 && (
                    <div
                      className="metadata-quick-keys"
                      aria-label="Existing metadata keys to remove"
                    >
                      <span className="hint">Existing:</span>
                      {existingMetadataKeys.slice(0, 8).map((key) => {
                        const active = parsedMetaRemoveKeys.includes(key);
                        return (
                          <button
                            key={key}
                            type="button"
                            className={`suggestion-chip${active ? ' is-selected' : ''}`}
                            aria-pressed={active}
                            disabled={submitting}
                            onClick={() => handleToggleRemoveKeyChip(key)}
                          >
                            {active ? `− ${key}` : key}
                          </button>
                        );
                      })}
                    </div>
                  )}
                </div>
              </div>
            )}
          </section>

          {/* Recurring bill link */}
          <section className="bulk-edit-section" aria-label="Recurring bill">
            <div className="field">
              <label htmlFor={recModeId}>Recurring bill link</label>
              <select
                id={recModeId}
                className="input"
                value={recurringMode}
                disabled={submitting}
                onChange={(e) => {
                  setRecurringMode(e.target.value as RecurringMode);
                  setError('');
                }}
              >
                <option value="unchanged">— Leave unchanged —</option>
                <option value="link" disabled={sortedRules.length === 0}>
                  {sortedRules.length === 0
                    ? 'Link to recurring bill (none in group)'
                    : 'Link to recurring bill…'}
                </option>
                <option value="unlink">Unlink from recurring bill</option>
              </select>
            </div>

            {recurringMode === 'link' && (
              <div className="bulk-edit-subpanel">
                <div className="field">
                  <label htmlFor={recRuleId}>Target recurring bill</label>
                  <select
                    id={recRuleId}
                    className="input"
                    value={recurringRuleId}
                    disabled={submitting}
                    onChange={(e) => setRecurringRuleId(e.target.value)}
                  >
                    <option value="">Select a recurring bill…</option>
                    {sortedRules.map((rule) => (
                      <option key={rule.id} value={rule.id}>
                        {rule.icon ? `${rule.icon} ` : ''}
                        {formatExpenseTitle(rule.payee, rule.description)}
                        {!rule.active ? ' (stopped)' : ''}
                      </option>
                    ))}
                  </select>
                </div>
              </div>
            )}
          </section>

          {/* Live preview */}
          <div className="bulk-edit-preview" aria-live="polite">
            <div className="bulk-edit-preview-title">
              Changes to apply to {count} {count === 1 ? 'expense' : 'expenses'}
            </div>
            {previewItems.length > 0 ? (
              <ul className="bulk-edit-preview-list">
                {previewItems.map((item) => (
                  <li key={item}>{item}</li>
                ))}
              </ul>
            ) : (
              <p className="hint" style={{ margin: 0 }}>
                Choose one or more fields above to preview changes.
              </p>
            )}
          </div>

          {error && (
            <div className="alert alert-danger" role="alert">
              {error}
            </div>
          )}

          <div className="modal-actions">
            <button type="button" className="btn" disabled={submitting} onClick={requestClose}>
              Cancel
            </button>
            <button
              type="submit"
              className="btn btn-primary"
              disabled={submitting || !hasValidChange}
            >
              {submitting
                ? 'Applying…'
                : `Apply to ${count} ${count === 1 ? 'expense' : 'expenses'}`}
            </button>
          </div>
        </form>
      </ModalDialog>
      <DiscardChangesDialog
        open={open && confirmDiscardOpen}
        onKeepEditing={() => setConfirmDiscardOpen(false)}
        onDiscard={() => {
          setConfirmDiscardOpen(false);
          onClose();
        }}
      />
    </>
  );
}
