import React from 'react';
import { BIONIC_SYMBOLS, type BionicElement } from '../design/symbols';

interface BionicGlyphProps {
  id: 'brandMark' | 'overview' | 'accounts' | 'models' | 'network' | 'diagnostics';
  size?: number;
  className?: string;
  gleamKey?: number;
  statusColor?: string;
}

function renderEl(el: BionicElement, idx: number, statusColor?: string): React.ReactElement {
  const attrs: Record<string, string> = {};
  for (const [rawKey, rawVal] of Object.entries(el.attrs)) {
    const key = rawKey.replace(/-([a-z])/g, (_, ch: string) => ch.toUpperCase());
    let val = rawVal;
    if (statusColor && val.includes('--mb-node-top')) {
      val = statusColor;
    }
    attrs[key] = val;
  }
  return React.createElement(el.tag, { key: idx, ...attrs });
}

export const BionicGlyph: React.FC<BionicGlyphProps> = ({
  id,
  size,
  className = '',
  gleamKey = 0,
  statusColor,
}) => {
  const spec = BIONIC_SYMBOLS[id];
  if (!spec) return null;
  const gleamClass = gleamKey > 0 ? 'mb-glyph-gleam' : '';
  return (
    <svg
      key={gleamKey}
      viewBox={spec.viewBox}
      width={size}
      height={size}
      className={`${gleamClass} ${className}`.trim()}
      aria-hidden="true"
      focusable="false"
    >
      {spec.elements.map((el, idx) => renderEl(el, idx, statusColor))}
    </svg>
  );
};
