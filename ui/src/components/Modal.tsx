import { useEffect, type ReactNode } from 'react';
import { createPortal } from 'react-dom';

// A dialog over the whole page. It is attached to the body: inside the page it
// would be drawn below the navigation bar, which has a higher layer. A viewer
// also closes on Escape and on a click beside it (dismissable); a form does not,
// because that would drop what was typed.
export function Modal({ label, onClose, dismissable, children }: { label: string; onClose: () => void; dismissable?: boolean; children: ReactNode }) {
  useEffect(() => {
    if (!dismissable) return;
    const onKey = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose(); };
    document.addEventListener('keydown', onKey);
    return () => document.removeEventListener('keydown', onKey);
  }, [onClose, dismissable]);
  return createPortal(
    <div className="fixed inset-0 z-50 flex items-center justify-center bg-black/70 backdrop-blur-sm p-4 text-gray-200 font-sans" role="dialog" aria-modal="true" aria-label={label}
      onMouseDown={e => { if (dismissable && e.target === e.currentTarget) onClose(); }}>
      {children}
    </div>,
    document.body,
  );
}
