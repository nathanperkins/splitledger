interface SpendingPaginationNavProps {
  page: number;
  totalPages: number;
  startIndex: number;
  endIndex: number;
  totalItems: number;
  ariaLabel: string;
  onPageChange: (nextPage: number) => void;
}

export function SpendingPaginationNav({
  page,
  totalPages,
  startIndex,
  endIndex,
  totalItems,
  ariaLabel,
  onPageChange,
}: SpendingPaginationNavProps) {
  if (totalPages <= 1) {
    return null;
  }

  return (
    <nav className="spending-pagination" aria-label={ariaLabel}>
      <span className="spending-pagination-range muted tabular">
        Showing {startIndex}–{endIndex} of {totalItems}
      </span>
      <div className="spending-pagination-controls">
        <button
          type="button"
          className="btn btn-sm spending-pagination-btn"
          disabled={page <= 1}
          onClick={() => onPageChange(page - 1)}
        >
          Previous
        </button>
        <span className="spending-pagination-status tabular">
          Page {page} of {totalPages}
        </span>
        <button
          type="button"
          className="btn btn-sm spending-pagination-btn"
          disabled={page >= totalPages}
          onClick={() => onPageChange(page + 1)}
        >
          Next
        </button>
      </div>
    </nav>
  );
}
