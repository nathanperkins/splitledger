/**
 * Synchronizes native :user-invalid CSS state with aria-invalid, dynamic aria-describedby
 * error links (only while invalid), and a single polite live region announcer.
 * Also falls back cleanly when :user-invalid is unsupported.
 */

let initialized = false;

type FormControl = HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement;

function isFormControl(el: EventTarget | null): el is FormControl {
  return (
    el instanceof HTMLInputElement ||
    el instanceof HTMLSelectElement ||
    el instanceof HTMLTextAreaElement
  );
}

function linkError(el: FormControl, shown: boolean): void {
  const errorId = el.dataset.error;
  if (!errorId) {
    return;
  }
  const ids = (el.getAttribute('aria-describedby') || '')
    .split(/\s+/)
    .filter((id) => id && id !== errorId);
  if (shown) {
    ids.push(errorId);
  }
  if (ids.length > 0) {
    el.setAttribute('aria-describedby', ids.join(' '));
  } else {
    el.removeAttribute('aria-describedby');
  }
}

function spokenText(node: HTMLElement): string {
  const copy = node.cloneNode(true) as HTMLElement;
  copy.querySelectorAll('[aria-hidden="true"]').forEach((n) => n.remove());
  copy.querySelectorAll('[role="img"][aria-label]').forEach((n) => {
    n.replaceWith(`${n.getAttribute('aria-label')}: `);
  });
  return (copy.textContent || '').replace(/\s+/g, ' ').trim();
}

export function initAriaInvalidIn(root: ParentNode = document): void {
  root.querySelectorAll('input, select, textarea').forEach((el) => {
    if (isFormControl(el) && !el.hasAttribute('aria-invalid')) {
      el.setAttribute('aria-invalid', 'false');
    }
  });
}

export function resetFieldAriaInvalid(el: HTMLElement | null): void {
  if (!el || !isFormControl(el)) {
    return;
  }
  el.setAttribute('aria-invalid', 'false');
  el.classList.remove('user-invalid-fallback', 'user-valid-fallback');
  linkError(el, false);
}

export function initGlobalFormValidation(): void {
  if (initialized || typeof document === 'undefined') {
    return;
  }
  initialized = true;

  const announcer = document.createElement('div');
  announcer.setAttribute('aria-live', 'polite');
  announcer.classList.add('visually-hidden');
  document.body.append(announcer);

  let announceTimer: number | undefined;
  let announcedField: FormControl | null = null;

  const announceError = (el: FormControl) => {
    const errorId = el.dataset.error;
    if (!errorId) {
      return;
    }
    const errorNode = document.getElementById(errorId);
    if (!errorNode) {
      return;
    }
    const labelText = el.labels?.[0] ? `${spokenText(el.labels[0])}: ` : '';
    window.clearTimeout(announceTimer);
    announcer.textContent = '';
    announcedField = el;
    announceTimer = window.setTimeout(() => {
      announcer.textContent = labelText + spokenText(errorNode);
    }, 500);
  };

  const supportsUserInvalid =
    typeof CSS !== 'undefined' &&
    typeof CSS.supports === 'function' &&
    CSS.supports('selector(:user-invalid)');

  if (supportsUserInvalid) {
    const flagged = new WeakSet<FormControl>();
    const announced = new WeakSet<FormControl>();

    const syncAria = (target: EventTarget | null, announce = false) => {
      if (!isFormControl(target)) {
        return;
      }
      const invalid = target.matches(':user-invalid');
      if (invalid) {
        if (announce && !announced.has(target)) {
          announceError(target);
          announced.add(target);
        }
        target.setAttribute('aria-invalid', 'true');
        linkError(target, true);
        flagged.add(target);
      } else if (flagged.has(target) || target.getAttribute('aria-invalid') !== 'true') {
        target.setAttribute('aria-invalid', 'false');
        linkError(target, false);
        flagged.delete(target);
        announced.delete(target);
        if (announcedField === target) {
          window.clearTimeout(announceTimer);
          announcer.textContent = '';
        }
      }
    };

    document.querySelectorAll('input, select, textarea').forEach((el) => syncAria(el));

    document.addEventListener('blur', (e) => syncAria(e.target, true), true);
    document.addEventListener('input', (e) => {
      if (isFormControl(e.target) && e.target.hasAttribute('aria-invalid')) {
        syncAria(e.target);
      }
    });
    document.addEventListener('change', (e) => syncAria(e.target, true), true);
    document.addEventListener(
      'invalid',
      (e) => {
        if (isFormControl(e.target)) {
          announced.add(e.target);
          syncAria(e.target);
        }
      },
      true,
    );
    document.addEventListener(
      'reset',
      (e) => {
        const form = e.target;
        if (form instanceof HTMLFormElement) {
          window.setTimeout(() => {
            Array.from(form.elements).forEach((el) => syncAria(el));
          }, 0);
        }
      },
      true,
    );
    return;
  }

  // Fallback for older browsers without :user-invalid support.
  const dirtyState = new WeakMap<FormControl, { hasInteracted: boolean; hasBlurred: boolean }>();
  const fallbackAnnounced = new WeakSet<FormControl>();

  const updateFallback = (input: FormControl, announce = false) => {
    const isValid = input.validity.valid;
    input.classList.toggle('user-invalid-fallback', !isValid);
    input.classList.toggle('user-valid-fallback', isValid);
    input.setAttribute('aria-invalid', isValid ? 'false' : 'true');
    linkError(input, !isValid);
    if (!isValid) {
      if (announce && !fallbackAnnounced.has(input)) {
        announceError(input);
        fallbackAnnounced.add(input);
      }
    } else {
      fallbackAnnounced.delete(input);
      if (announcedField === input) {
        window.clearTimeout(announceTimer);
        announcer.textContent = '';
      }
    }
  };

  initAriaInvalidIn(document);

  const handleFallbackEvent = (event: Event) => {
    if (event.type === 'reset' && event.target instanceof HTMLFormElement) {
      for (const control of Array.from(event.target.elements)) {
        if (isFormControl(control)) {
          dirtyState.delete(control);
          fallbackAnnounced.delete(control);
          control.classList.remove('user-invalid-fallback', 'user-valid-fallback');
          control.setAttribute('aria-invalid', 'false');
          linkError(control, false);
        }
      }
      return;
    }
    const target = event.target;
    if (!isFormControl(target)) {
      return;
    }
    if (event.type === 'invalid') {
      dirtyState.set(target, { hasInteracted: true, hasBlurred: true });
      fallbackAnnounced.add(target);
      updateFallback(target, false);
      return;
    }
    if (event.type === 'input' || event.type === 'change') {
      const state = dirtyState.get(target) || { hasInteracted: false, hasBlurred: false };
      state.hasInteracted = true;
      dirtyState.set(target, state);
      if (state.hasBlurred) {
        updateFallback(target, event.type === 'change');
      }
    } else if (event.type === 'blur') {
      const state = dirtyState.get(target) || { hasInteracted: false, hasBlurred: false };
      state.hasBlurred = true;
      dirtyState.set(target, state);
      if (state.hasInteracted) {
        updateFallback(target, true);
      }
    }
  };

  document.addEventListener('blur', handleFallbackEvent, true);
  document.addEventListener('input', handleFallbackEvent);
  document.addEventListener('change', handleFallbackEvent, true);
  document.addEventListener('invalid', handleFallbackEvent, true);
  document.addEventListener('reset', handleFallbackEvent, true);
}
