import assert from 'node:assert/strict';
import { describe, it } from 'node:test';

import { buildShareUrl, copyTextToClipboard } from './share.ts';

describe('buildShareUrl', () => {
  it('builds canonical absolute URLs for expense, refund, settlement, and recurring routes', () => {
    const origin = 'https://ledger.example.com/';

    assert.equal(
      buildShareUrl({ kind: 'expense', groupId: 'g-1', expenseId: 'e-1' }, origin),
      'https://ledger.example.com/groups/g-1/expenses/e-1',
    );
    assert.equal(
      buildShareUrl(
        { kind: 'expense', groupId: 'g-1', expenseId: 'e-1', refundId: 'r-1' },
        origin,
      ),
      'https://ledger.example.com/groups/g-1/expenses/e-1?refund=r-1',
    );
    assert.equal(
      buildShareUrl({ kind: 'settlement', groupId: 'g-1', checkpointId: 'cp-2' }, origin),
      'https://ledger.example.com/groups/g-1/settlements/cp-2',
    );
    assert.equal(
      buildShareUrl({ kind: 'recurring', groupId: 'g-1', ruleId: 'rule-3' }, origin),
      'https://ledger.example.com/groups/g-1/recurring/rule-3',
    );
  });

  it('normalizes relative string paths and falls back to path without origin', () => {
    assert.equal(
      buildShareUrl('groups/g-1/expenses/e-1', 'https://ledger.example.com'),
      'https://ledger.example.com/groups/g-1/expenses/e-1',
    );
    assert.equal(
      buildShareUrl({ kind: 'expense', groupId: 'g-1', expenseId: 'e-1' }, ''),
      '/groups/g-1/expenses/e-1',
    );
  });
});

describe('copyTextToClipboard', () => {
  it('returns false immediately for empty strings', async () => {
    assert.equal(await copyTextToClipboard(''), false);
  });

  it('uses navigator.clipboard.writeText when available in a secure context and resolves true', async () => {
    const origNav = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
    const origWin = Object.getOwnPropertyDescriptor(globalThis, 'window');
    let written = '';
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      value: { isSecureContext: true },
    });
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: {
        clipboard: {
          writeText: async (text: string) => {
            written = text;
          },
        },
      },
    });
    try {
      const ok = await copyTextToClipboard('https://ledger.example.com/groups/g-1/expenses/e-1');
      assert.equal(ok, true);
      assert.equal(written, 'https://ledger.example.com/groups/g-1/expenses/e-1');
    } finally {
      if (origNav) {
        Object.defineProperty(globalThis, 'navigator', origNav);
      } else {
        Reflect.deleteProperty(globalThis, 'navigator');
      }
      if (origWin) {
        Object.defineProperty(globalThis, 'window', origWin);
      } else {
        Reflect.deleteProperty(globalThis, 'window');
      }
    }
  });

  it('falls back to execCommand when clipboard.writeText rejects and restores focus', async () => {
    const origNav = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
    const origWin = Object.getOwnPropertyDescriptor(globalThis, 'window');
    const origDoc = Object.getOwnPropertyDescriptor(globalThis, 'document');
    let copiedText = '';
    let restoredFocus = false;
    let removed = false;
    const prevEl = {
      focus: () => {
        restoredFocus = true;
      },
    };
    const fakeTextarea = {
      value: '',
      style: {} as Record<string, string>,
      setAttribute: () => {},
      select: () => {
        copiedText = fakeTextarea.value;
      },
      remove: () => {
        removed = true;
      },
    };
    Object.defineProperty(globalThis, 'window', {
      configurable: true,
      value: { isSecureContext: true },
    });
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: {
        clipboard: {
          writeText: async () => {
            throw new Error('denied');
          },
        },
      },
    });
    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      value: {
        activeElement: prevEl,
        body: { append: () => {} },
        createElement: () => fakeTextarea,
        execCommand: (cmd: string) => cmd === 'copy',
      },
    });
    try {
      const ok = await copyTextToClipboard('https://ledger.example.com/test');
      assert.equal(ok, true);
      assert.equal(copiedText, 'https://ledger.example.com/test');
      assert.equal(removed, true);
      assert.equal(restoredFocus, true);
    } finally {
      if (origNav) {
        Object.defineProperty(globalThis, 'navigator', origNav);
      } else {
        Reflect.deleteProperty(globalThis, 'navigator');
      }
      if (origWin) {
        Object.defineProperty(globalThis, 'window', origWin);
      } else {
        Reflect.deleteProperty(globalThis, 'window');
      }
      if (origDoc) {
        Object.defineProperty(globalThis, 'document', origDoc);
      } else {
        Reflect.deleteProperty(globalThis, 'document');
      }
    }
  });

  it('returns false when both clipboard API and document fallback are unavailable', async () => {
    const origNav = Object.getOwnPropertyDescriptor(globalThis, 'navigator');
    const origDoc = Object.getOwnPropertyDescriptor(globalThis, 'document');
    Object.defineProperty(globalThis, 'navigator', {
      configurable: true,
      value: {},
    });
    Object.defineProperty(globalThis, 'document', {
      configurable: true,
      value: undefined,
    });
    try {
      assert.equal(await copyTextToClipboard('https://ledger.example.com/test'), false);
    } finally {
      if (origNav) {
        Object.defineProperty(globalThis, 'navigator', origNav);
      } else {
        Reflect.deleteProperty(globalThis, 'navigator');
      }
      if (origDoc) {
        Object.defineProperty(globalThis, 'document', origDoc);
      } else {
        Reflect.deleteProperty(globalThis, 'document');
      }
    }
  });
});
