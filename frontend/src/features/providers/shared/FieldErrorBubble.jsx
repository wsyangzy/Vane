import { useEffect, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

const FieldErrorBubble = ({ error, attempt = 0, children }) => {
  const anchor = useRef(null);
  const bubble = useRef(null);
  const [dismissedAttempt, setDismissedAttempt] = useState(null);
  const [position, setPosition] = useState(null);
  const visible = Boolean(error) && dismissedAttempt !== attempt;

  useEffect(() => {
    if (!error || dismissedAttempt === attempt) return undefined;
    const timer = window.setTimeout(() => setDismissedAttempt(attempt), 2800);
    return () => window.clearTimeout(timer);
  }, [attempt, dismissedAttempt, error]);

  useEffect(() => {
    if (!visible) return undefined;

    let frame = 0;
    const updatePosition = () => {
      window.cancelAnimationFrame(frame);
      frame = window.requestAnimationFrame(() => {
        const field = anchor.current?.querySelector('input, textarea');
        const message = bubble.current;
        if (!field || !message) return;

        const fieldBounds = field.getBoundingClientRect();
        const messageBounds = message.getBoundingClientRect();
        const edge = 8;
        const belowTop = fieldBounds.bottom + 8;
        const aboveTop = fieldBounds.top - messageBounds.height - 8;
        const placeAbove = belowTop + messageBounds.height > window.innerHeight - edge && aboveTop >= edge;
        const top = placeAbove ? aboveTop : Math.min(belowTop, window.innerHeight - messageBounds.height - edge);
        const left = Math.max(edge, Math.min(fieldBounds.left, window.innerWidth - messageBounds.width - edge));
        setPosition({ top, left, placement: placeAbove ? 'top' : 'bottom', attempt });
      });
    };

    updatePosition();
    window.addEventListener('resize', updatePosition);
    window.addEventListener('scroll', updatePosition, true);
    return () => {
      window.cancelAnimationFrame(frame);
      window.removeEventListener('resize', updatePosition);
      window.removeEventListener('scroll', updatePosition, true);
    };
  }, [attempt, visible, error]);

  const activePosition = position?.attempt === attempt ? position : null;

  return (
    <div ref={anchor} className="field-error-anchor" data-invalid={error ? 'true' : undefined}>
      {children}
      {visible && typeof document !== 'undefined' && document.body && createPortal(
        <span
          ref={bubble}
          className="field-error-bubble"
          data-visible="true"
          data-placement={activePosition?.placement || 'bottom'}
          data-positioned={activePosition ? 'true' : undefined}
          role="alert"
          style={activePosition ? { top: activePosition.top, left: activePosition.left } : undefined}
        >
          {error}
        </span>,
        document.body
      )}
    </div>
  );
};

export default FieldErrorBubble;
