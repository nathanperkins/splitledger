import { useEffect, useMemo, useRef, useState } from 'react';
import {
  api,
  type LinkableExpenseDTO,
  type RecurringRuleDetailDTO,
} from '../../api/client';
import { scoreLinkCandidateMatch } from './recurringDetailHelpers';

type RecurringInstance = RecurringRuleDetailDTO['instances'][number];

interface UseRecurringLinkingArgs {
  groupId: string;
  ruleId: string;
  detail: RecurringRuleDetailDTO | null;
  setActionError: (msg: string) => void;
  setStatusMsg: (msg: string) => void;
  clearStatus: () => void;
  onMutated: () => void;
  triggerReload: () => void;
}

export function useRecurringLinking({
  groupId,
  ruleId,
  detail,
  setActionError,
  setStatusMsg,
  clearStatus,
  onMutated,
  triggerReload,
}: UseRecurringLinkingArgs) {
  const [linkModalOpen, setLinkModalOpen] = useState(false);
  const [linkQuery, setLinkQuery] = useState('');
  const [linkCandidates, setLinkCandidates] = useState<LinkableExpenseDTO[]>([]);
  const [linkHasMore, setLinkHasMore] = useState(false);
  const [linkTotalCount, setLinkTotalCount] = useState(0);
  const [linkLoading, setLinkLoading] = useState(false);
  const [linkError, setLinkError] = useState('');
  const [selectedLinks, setSelectedLinks] = useState<Map<string, { reassigned: boolean }>>(
    () => new Map(),
  );
  const [linking, setLinking] = useState(false);
  const [unlinkingId, setUnlinkingId] = useState<string | null>(null);
  const unlinkingRef = useRef(false);
  const activeRuleKeyRef = useRef(`${groupId}:${ruleId}`);
  activeRuleKeyRef.current = `${groupId}:${ruleId}`;
  const [unlinkTarget, setUnlinkTarget] = useState<RecurringInstance | null>(null);
  const [unlinkError, setUnlinkError] = useState('');
  const [selectedInstanceIds, setSelectedInstanceIds] = useState<Set<string>>(() => new Set());
  const [bulkUnlinkConfirmOpen, setBulkUnlinkConfirmOpen] = useState(false);
  const [bulkUnlinking, setBulkUnlinking] = useState(false);
  const [bulkUnlinkError, setBulkUnlinkError] = useState('');
  const linkSeqRef = useRef(0);
  const selectAllRef = useRef<HTMLInputElement>(null);
  const instanceSelectAllRef = useRef<HTMLInputElement>(null);

  // Debounced live search when Link Existing Expense modal is open.
  useEffect(() => {
    if (!linkModalOpen) {
      return;
    }
    const seq = ++linkSeqRef.current;
    const controller = new AbortController();
    setLinkLoading(true);
    setLinkError('');
    const timer = window.setTimeout(() => {
      api
        .listLinkableExpenses(groupId, ruleId, linkQuery, controller.signal)
        .then((res) => {
          if (!controller.signal.aborted && seq === linkSeqRef.current) {
            setLinkCandidates(res.expenses);
            setLinkHasMore(res.hasMore);
            setLinkTotalCount(res.totalCount);
            setLinkLoading(false);
          }
        })
        .catch((err) => {
          if (!controller.signal.aborted && seq === linkSeqRef.current) {
            setLinkError(
              err instanceof Error ? err.message : 'Failed to load linkable expenses.',
            );
            setLinkLoading(false);
          }
        });
    }, 150);
    return () => {
      window.clearTimeout(timer);
      controller.abort();
    };
  }, [linkModalOpen, groupId, ruleId, linkQuery]);

  const openLinkModal = () => {
    setLinkError('');
    setLinkQuery('');
    setSelectedLinks(new Map());
    setLinkModalOpen(true);
  };

  const closeLinkModal = (force = false) => {
    if (linking && !force) {
      return;
    }
    setLinkModalOpen(false);
    setLinkQuery('');
    setLinkError('');
    setSelectedLinks(new Map());
  };

  const sortedLinkCandidates = useMemo(() => {
    const rule = detail?.rule;
    if (!rule || linkCandidates.length <= 1) {
      return linkCandidates;
    }
    return linkCandidates
      .map((cand, index) => ({
        cand,
        score: scoreLinkCandidateMatch(rule, cand),
        alreadyLinked: Boolean(cand.current_recurring_rule_id),
        index,
      }))
      .sort((a, b) => {
        if (a.score !== b.score) {
          return b.score - a.score;
        }
        if (a.alreadyLinked !== b.alreadyLinked) {
          return a.alreadyLinked ? 1 : -1;
        }
        return a.index - b.index;
      })
      .map((entry) => entry.cand);
  }, [detail?.rule, linkCandidates]);

  const selectableLinkIds = useMemo(
    () => sortedLinkCandidates.filter((c) => !c.current_recurring_rule_id).map((c) => c.id),
    [sortedLinkCandidates],
  );

  const selectedSelectableCount = useMemo(
    () => selectableLinkIds.reduce((count, id) => count + (selectedLinks.has(id) ? 1 : 0), 0),
    [selectableLinkIds, selectedLinks],
  );

  const allSelectableChecked =
    selectableLinkIds.length > 0 && selectedSelectableCount === selectableLinkIds.length;
  const someSelectableChecked = selectedSelectableCount > 0 && !allSelectableChecked;

  useEffect(() => {
    if (selectAllRef.current) {
      selectAllRef.current.indeterminate = someSelectableChecked;
    }
  }, [someSelectableChecked, linkModalOpen, linkLoading, selectableLinkIds.length]);

  const selectedReassignCount = useMemo(() => {
    let count = 0;
    for (const meta of selectedLinks.values()) {
      if (meta.reassigned) {
        count++;
      }
    }
    return count;
  }, [selectedLinks]);

  const hiddenSelectedCount = useMemo(() => {
    if (selectedLinks.size === 0) {
      return 0;
    }
    const visibleIds = new Set(sortedLinkCandidates.map((c) => c.id));
    let hidden = 0;
    for (const id of selectedLinks.keys()) {
      if (!visibleIds.has(id)) {
        hidden++;
      }
    }
    return hidden;
  }, [selectedLinks, sortedLinkCandidates]);

  const handleToggleLinkCandidate = (cand: LinkableExpenseDTO) => {
    setSelectedLinks((prev) => {
      const next = new Map(prev);
      if (next.has(cand.id)) {
        next.delete(cand.id);
      } else {
        next.set(cand.id, { reassigned: Boolean(cand.current_recurring_rule_id) });
      }
      return next;
    });
  };

  const handleToggleSelectAll = () => {
    if (selectableLinkIds.length === 0) {
      return;
    }
    setSelectedLinks((prev) => {
      const next = new Map(prev);
      if (allSelectableChecked) {
        for (const id of selectableLinkIds) {
          next.delete(id);
        }
      } else {
        for (const id of selectableLinkIds) {
          next.set(id, { reassigned: false });
        }
      }
      return next;
    });
  };

  const handleBulkAttach = async () => {
    if (linking || selectedLinks.size === 0) {
      return;
    }
    setLinkError('');
    setActionError('');
    clearStatus();
    setLinking(true);
    const ids = Array.from(selectedLinks.keys());
    try {
      const res = await api.bulkAttachExpensesToRecurring(groupId, ruleId, ids);
      closeLinkModal(true);
      const count = res.linked_count;
      if (count === 0) {
        setStatusMsg('Selected expenses are already linked to this recurring bill.');
      } else if (count === 1) {
        setStatusMsg(
          res.reassigned_count > 0
            ? '1 expense reassigned to this recurring bill.'
            : '1 expense linked to this recurring bill.',
        );
      } else if (res.reassigned_count > 0) {
        setStatusMsg(
          `${count} expenses linked to this recurring bill (${res.reassigned_count} reassigned).`,
        );
      } else {
        setStatusMsg(`${count} expenses linked to this recurring bill.`);
      }
      onMutated();
      triggerReload();
    } catch (err) {
      setLinkError(
        err instanceof Error ? err.message : 'Failed to link selected expenses.',
      );
    } finally {
      setLinking(false);
    }
  };

  const handleDetach = async (expenseId: string) => {
    if (unlinkingRef.current || unlinkingId || bulkUnlinking) {
      return;
    }
    const keyAtStart = `${groupId}:${ruleId}`;
    unlinkingRef.current = true;
    setActionError('');
    setUnlinkError('');
    clearStatus();
    setUnlinkingId(expenseId);
    try {
      await api.detachExpenseFromRecurring(groupId, ruleId, expenseId);
      if (activeRuleKeyRef.current !== keyAtStart) {
        return;
      }
      setUnlinkTarget(null);
      setSelectedInstanceIds((prev) => {
        if (!prev.has(expenseId)) return prev;
        const next = new Set(prev);
        next.delete(expenseId);
        return next;
      });
      setStatusMsg('Expense unlinked from this recurring bill.');
      onMutated();
      triggerReload();
    } catch (err) {
      if (activeRuleKeyRef.current === keyAtStart) {
        setUnlinkError(
          err instanceof Error ? err.message : 'Failed to unlink expense.',
        );
      }
    } finally {
      if (activeRuleKeyRef.current === keyAtStart) {
        unlinkingRef.current = false;
        setUnlinkingId(null);
      }
    }
  };

  useEffect(() => {
    unlinkingRef.current = false;
    setUnlinkingId(null);
    setUnlinkTarget(null);
    setUnlinkError('');
    setSelectedInstanceIds(new Set());
    setBulkUnlinkConfirmOpen(false);
    setBulkUnlinkError('');
  }, [groupId, ruleId]);

  useEffect(() => {
    const currentInstances = detail?.instances ?? [];
    if (currentInstances.length === 0) {
      setSelectedInstanceIds((prev) => (prev.size === 0 ? prev : new Set()));
      return;
    }
    const validIds = new Set(currentInstances.map((inst) => inst.id));
    setSelectedInstanceIds((prev) => {
      if (prev.size === 0) return prev;
      let changed = false;
      const next = new Set<string>();
      for (const id of prev) {
        if (validIds.has(id)) {
          next.add(id);
        } else {
          changed = true;
        }
      }
      return changed ? next : prev;
    });
  }, [detail?.instances]);

  const instanceList = useMemo(() => detail?.instances ?? [], [detail?.instances]);
  const selectedInstances = useMemo(
    () => instanceList.filter((inst) => selectedInstanceIds.has(inst.id)),
    [instanceList, selectedInstanceIds],
  );
  const selectedInstanceCount = selectedInstances.length;
  const allInstancesSelected =
    instanceList.length > 0 && selectedInstanceCount === instanceList.length;
  const someInstancesSelected = selectedInstanceCount > 0 && !allInstancesSelected;

  useEffect(() => {
    if (instanceSelectAllRef.current) {
      instanceSelectAllRef.current.indeterminate = someInstancesSelected;
    }
  }, [someInstancesSelected, instanceList.length]);

  useEffect(() => {
    if (bulkUnlinkConfirmOpen && selectedInstanceCount === 0 && !bulkUnlinking) {
      setBulkUnlinkConfirmOpen(false);
      setBulkUnlinkError('');
    }
  }, [bulkUnlinkConfirmOpen, selectedInstanceCount, bulkUnlinking]);

  const handleToggleInstance = (expenseId: string) => {
    setSelectedInstanceIds((prev) => {
      const next = new Set(prev);
      if (next.has(expenseId)) {
        next.delete(expenseId);
      } else {
        next.add(expenseId);
      }
      return next;
    });
  };

  const handleToggleSelectAllInstances = () => {
    if (instanceList.length === 0) {
      return;
    }
    setSelectedInstanceIds((prev) => {
      if (prev.size === instanceList.length) {
        return new Set();
      }
      return new Set(instanceList.map((inst) => inst.id));
    });
  };

  const closeBulkUnlinkModal = (force = false) => {
    if (bulkUnlinking && !force) {
      return;
    }
    setBulkUnlinkConfirmOpen(false);
    setBulkUnlinkError('');
  };

  const handleBulkDetach = async () => {
    if (bulkUnlinking || selectedInstanceCount === 0) {
      return;
    }
    setBulkUnlinkError('');
    setActionError('');
    clearStatus();
    setBulkUnlinking(true);
    const ids = selectedInstances.map((inst) => inst.id);
    try {
      const res = await api.bulkDetachExpensesFromRecurring(groupId, ruleId, ids);
      closeBulkUnlinkModal(true);
      setSelectedInstanceIds(new Set());
      const count = res.unlinked_count;
      if (count === 0) {
        setStatusMsg('Selected expenses were already unlinked from this recurring bill.');
      } else if (count === 1) {
        setStatusMsg('1 expense unlinked from this recurring bill.');
      } else {
        setStatusMsg(`${count} expenses unlinked from this recurring bill.`);
      }
      onMutated();
      triggerReload();
    } catch (err) {
      setBulkUnlinkError(
        err instanceof Error ? err.message : 'Failed to unlink selected expenses.',
      );
    } finally {
      setBulkUnlinking(false);
    }
  };

  const openSingleUnlink = (inst: RecurringInstance) => {
    setUnlinkError('');
    setUnlinkTarget(inst);
  };

  const cancelSingleUnlink = () => {
    setUnlinkTarget(null);
    setUnlinkError('');
  };

  const openBulkUnlinkConfirm = () => {
    setBulkUnlinkError('');
    setBulkUnlinkConfirmOpen(true);
  };

  const clearSelectedInstances = () => {
    setSelectedInstanceIds(new Set());
  };

  const clearSelectedLinks = () => {
    setSelectedLinks(new Map());
  };

  return {
    linkModalOpen,
    linkQuery,
    setLinkQuery,
    linkHasMore,
    linkTotalCount,
    linkLoading,
    linkError,
    selectedLinks,
    linking,
    selectAllRef,
    sortedLinkCandidates,
    selectableLinkIds,
    allSelectableChecked,
    selectedReassignCount,
    hiddenSelectedCount,
    openLinkModal,
    closeLinkModal,
    handleToggleLinkCandidate,
    handleToggleSelectAll,
    clearSelectedLinks,
    handleBulkAttach,
    unlinkingId,
    unlinkTarget,
    unlinkError,
    selectedInstanceIds,
    selectedInstances,
    selectedInstanceCount,
    allInstancesSelected,
    instanceSelectAllRef,
    bulkUnlinkConfirmOpen,
    bulkUnlinking,
    bulkUnlinkError,
    handleDetach,
    handleToggleInstance,
    handleToggleSelectAllInstances,
    clearSelectedInstances,
    openSingleUnlink,
    cancelSingleUnlink,
    openBulkUnlinkConfirm,
    closeBulkUnlinkModal,
    handleBulkDetach,
  };
}
