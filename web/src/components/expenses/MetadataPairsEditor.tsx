import { useId, useMemo, useRef } from 'react';

export const MAX_METADATA_ENTRIES = 30;
export const MAX_METADATA_KEY_LENGTH = 64;
export const MAX_METADATA_VALUE_LENGTH = 500;
export const DEFAULT_METADATA_KEYS = ['order_id', 'store', 'note', 'receipt_ref'] as const;

export interface MetadataPairRow {
  rowId: string;
  key: string;
  value: string;
}

export interface CompiledMetadataResult {
  metadata?: Record<string, string>;
  hasEntries: boolean;
  error?: string;
  duplicateKeys: string[];
  blankKeyRowIds: string[];
  overLengthKeyRowIds: string[];
  overLengthValueRowIds: string[];
  filledCount: number;
}

let nextLocalPairSeq = 1;

export function makeMetadataPairRow(key = '', value = ''): MetadataPairRow {
  const rowId = `meta-row-${nextLocalPairSeq++}`;
  return { rowId, key, value };
}

export function createMetadataPairsFromRecord(
  record?: Record<string, string> | null,
): MetadataPairRow[] {
  if (!record) {
    return [];
  }
  const entries = Object.entries(record);
  if (entries.length === 0) {
    return [];
  }
  return entries.map(([key, value]) => makeMetadataPairRow(key, value));
}

export function hasFilledMetadataPairs(pairs: MetadataPairRow[]): boolean {
  return pairs.some((row) => row.key.trim() !== '' || row.value.trim() !== '');
}

/** Stable serialization of metadata rows ignoring ephemeral rowIds and empty blank rows. */
export function serializeMetadataPairs(pairs: MetadataPairRow[]): string {
  return JSON.stringify(
    pairs
      .filter((row) => row.key.trim() !== '' || row.value.trim() !== '')
      .map((row) => [row.key, row.value]),
  );
}

const utf8Encoder = new TextEncoder();

function byteLength(s: string): number {
  return utf8Encoder.encode(s).length;
}

export function compileMetadataDraft(pairs: MetadataPairRow[]): CompiledMetadataResult {
  const seenKeys = new Set<string>();
  const duplicateKeySet = new Set<string>();
  const blankKeyRowIds: string[] = [];
  const overLengthKeyRowIds: string[] = [];
  const overLengthValueRowIds: string[] = [];
  const metadata: Record<string, string> = {};
  let filledCount = 0;

  for (const row of pairs) {
    const trimmedKey = row.key.trim();
    const hasValue = row.value.trim() !== '';

    if (trimmedKey === '') {
      if (hasValue) {
        blankKeyRowIds.push(row.rowId);
      }
      continue;
    }

    filledCount += 1;

    if (byteLength(trimmedKey) > MAX_METADATA_KEY_LENGTH) {
      overLengthKeyRowIds.push(row.rowId);
    }
    if (byteLength(row.value) > MAX_METADATA_VALUE_LENGTH) {
      overLengthValueRowIds.push(row.rowId);
    }

    if (seenKeys.has(trimmedKey)) {
      duplicateKeySet.add(trimmedKey);
      continue;
    }
    seenKeys.add(trimmedKey);
    metadata[trimmedKey] = row.value;
  }

  const duplicateKeys = Array.from(duplicateKeySet);
  let error: string | undefined;

  if (duplicateKeys.length > 0) {
    error =
      duplicateKeys.length === 1
        ? `Duplicate metadata key "${duplicateKeys[0]}". Each key must be unique.`
        : `Duplicate metadata keys: ${duplicateKeys.map((k) => `"${k}"`).join(', ')}. Each key must be unique.`;
  } else if (blankKeyRowIds.length > 0) {
    error = 'Enter a key for every metadata row that has a value.';
  } else if (filledCount > MAX_METADATA_ENTRIES) {
    error = `At most ${MAX_METADATA_ENTRIES} metadata pairs are allowed per expense.`;
  } else if (overLengthKeyRowIds.length > 0) {
    error = `Metadata keys must be ${MAX_METADATA_KEY_LENGTH} bytes or fewer.`;
  } else if (overLengthValueRowIds.length > 0) {
    error = `Metadata values must be ${MAX_METADATA_VALUE_LENGTH} bytes or fewer.`;
  }

  return {
    metadata: filledCount > 0 ? metadata : undefined,
    hasEntries: filledCount > 0,
    error,
    duplicateKeys,
    blankKeyRowIds,
    overLengthKeyRowIds,
    overLengthValueRowIds,
    filledCount,
  };
}

interface MetadataPairsEditorProps {
  pairs: MetadataPairRow[];
  onChange: (next: MetadataPairRow[]) => void;
  existingKeys?: string[];
  idPrefix?: string;
  label?: string;
  helperText?: string;
  disabled?: boolean;
}

export function MetadataPairsEditor({
  pairs,
  onChange,
  existingKeys = [],
  idPrefix,
  label = 'Metadata (optional)',
  helperText = 'Attach key/value references like order_id, store, note, or receipt_ref.',
  disabled = false,
}: MetadataPairsEditorProps) {
  const autoPrefix = useId();
  const prefix = idPrefix || autoPrefix;
  const datalistId = `${prefix}-datalist`;
  const errorId = `${prefix}-error`;
  const hintId = `${prefix}-hint`;
  const nextRowFocusRef = useRef<string | null>(null);

  const compiled = useMemo(() => compileMetadataDraft(pairs), [pairs]);

  const suggestionKeys = useMemo(() => {
    const seen = new Set<string>();
    const merged: string[] = [];
    for (const raw of [...existingKeys, ...DEFAULT_METADATA_KEYS]) {
      const k = raw.trim();
      if (!k || seen.has(k)) {
        continue;
      }
      seen.add(k);
      merged.push(k);
    }
    return merged;
  }, [existingKeys]);

  const activeKeySet = useMemo(
    () => new Set(pairs.map((row) => row.key.trim()).filter(Boolean)),
    [pairs],
  );

  const quickAddKeys = useMemo(
    () => suggestionKeys.filter((k) => !activeKeySet.has(k)).slice(0, 6),
    [suggestionKeys, activeKeySet],
  );

  const duplicateKeySet = useMemo(
    () => new Set(compiled.duplicateKeys),
    [compiled.duplicateKeys],
  );
  const blankKeyRowSet = useMemo(
    () => new Set(compiled.blankKeyRowIds),
    [compiled.blankKeyRowIds],
  );
  const overLengthKeySet = useMemo(
    () => new Set(compiled.overLengthKeyRowIds),
    [compiled.overLengthKeyRowIds],
  );
  const overLengthValueSet = useMemo(
    () => new Set(compiled.overLengthValueRowIds),
    [compiled.overLengthValueRowIds],
  );

  const atLimit = pairs.length >= MAX_METADATA_ENTRIES;

  const handleAddPair = (presetKey = '') => {
    if (disabled || atLimit) {
      return;
    }
    const row = makeMetadataPairRow(presetKey, '');
    nextRowFocusRef.current = row.rowId;
    onChange([...pairs, row]);
  };

  const handleUpdate = (rowId: string, patch: Partial<Pick<MetadataPairRow, 'key' | 'value'>>) => {
    onChange(pairs.map((row) => (row.rowId === rowId ? { ...row, ...patch } : row)));
  };

  const handleRemove = (rowId: string) => {
    onChange(pairs.filter((row) => row.rowId !== rowId));
  };

  return (
    <fieldset className="metadata-editor fieldset-plain" aria-describedby={compiled.error ? `${hintId} ${errorId}` : hintId}>
      <div className="metadata-editor-header">
        <legend className="metadata-editor-legend">{label}</legend>
        <div className="metadata-editor-header-right">
          <span
            className={`metadata-count tabular${atLimit ? ' is-limit' : ''}`}
            aria-label={`${pairs.length} of ${MAX_METADATA_ENTRIES} metadata pairs`}
          >
            {pairs.length}/{MAX_METADATA_ENTRIES}
          </span>
          <button
            type="button"
            className="btn btn-sm"
            disabled={disabled || atLimit}
            onClick={() => handleAddPair('')}
          >
            + Add pair
          </button>
        </div>
      </div>

      <p id={hintId} className="hint" style={{ margin: 0 }}>
        {helperText}
      </p>

      <datalist id={datalistId}>
        {suggestionKeys.map((key) => (
          <option key={key} value={key} />
        ))}
      </datalist>

      {pairs.length > 0 && (
        <div className="metadata-pairs-list">
          {pairs.map((row, idx) => {
            const trimmedKey = row.key.trim();
            const isDuplicate = trimmedKey !== '' && duplicateKeySet.has(trimmedKey);
            const isBlankError = blankKeyRowSet.has(row.rowId);
            const isKeyTooLong = overLengthKeySet.has(row.rowId);
            const isValTooLong = overLengthValueSet.has(row.rowId);
            const keyInvalid = isDuplicate || isBlankError || isKeyTooLong;
            const keyInputId = `${prefix}-key-${idx}`;
            const valInputId = `${prefix}-val-${idx}`;
            return (
              <div key={row.rowId} className="metadata-pair-row">
                <input
                  id={keyInputId}
                  type="text"
                  list={datalistId}
                  className={`input input-compact mono${keyInvalid ? ' is-invalid' : ''}`}
                  placeholder="Key (e.g. order_id)"
                  aria-label={`Metadata key ${idx + 1}`}
                  aria-invalid={keyInvalid ? 'true' : 'false'}
                  aria-describedby={compiled.error && keyInvalid ? errorId : undefined}
                  autoComplete="off"
                  disabled={disabled}
                  value={row.key}
                  ref={(el) => {
                    if (el && nextRowFocusRef.current === row.rowId) {
                      nextRowFocusRef.current = null;
                      if (row.key) {
                        const valEl = document.getElementById(valInputId);
                        if (valEl instanceof HTMLInputElement) {
                          valEl.focus();
                          return;
                        }
                      }
                      el.focus();
                    }
                  }}
                  onChange={(e) => handleUpdate(row.rowId, { key: e.target.value })}
                />
                <input
                  id={valInputId}
                  type="text"
                  className={`input input-compact${isValTooLong ? ' is-invalid' : ''}`}
                  placeholder="Value"
                  aria-label={`Metadata value ${idx + 1}`}
                  aria-invalid={isValTooLong ? 'true' : 'false'}
                  aria-describedby={compiled.error && isValTooLong ? errorId : undefined}
                  disabled={disabled}
                  value={row.value}
                  onChange={(e) => handleUpdate(row.rowId, { value: e.target.value })}
                />
                <button
                  type="button"
                  className="btn btn-sm metadata-pair-remove"
                  aria-label={`Remove metadata pair ${idx + 1}`}
                  title={`Remove metadata pair ${idx + 1}`}
                  disabled={disabled}
                  onClick={() => handleRemove(row.rowId)}
                >
                  ×
                </button>
              </div>
            );
          })}
        </div>
      )}

      {quickAddKeys.length > 0 && !atLimit && !disabled && (
        <div className="metadata-quick-keys" aria-label="Suggested metadata keys">
          <span className="hint">Keys:</span>
          {quickAddKeys.map((key) => (
            <button
              key={key}
              type="button"
              className="suggestion-chip"
              aria-label={`Add metadata key ${key}`}
              onClick={() => handleAddPair(key)}
            >
              + {key}
            </button>
          ))}
        </div>
      )}

      {compiled.error && (
        <div id={errorId} className="metadata-error" role="alert">
          {compiled.error}
        </div>
      )}
    </fieldset>
  );
}
