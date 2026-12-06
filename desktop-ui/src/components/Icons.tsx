import React from 'react';

type IconProps = { size?: number; className?: string };

const Base: React.FC<IconProps & { children: React.ReactNode }> = ({
  size = 15,
  className,
  children,
}) => (
  <svg
    width={size}
    height={size}
    viewBox="0 0 16 16"
    fill="none"
    stroke="currentColor"
    strokeWidth="1.5"
    strokeLinecap="square"
    strokeLinejoin="miter"
    aria-hidden="true"
    className={className}
  >
    {children}
  </svg>
);

export const IconPlay: React.FC<IconProps> = (p) => (
  <Base {...p}><polygon points="4.5,2.5 13,8 4.5,13.5" fill="currentColor" stroke="none" /></Base>
);

export const IconStop: React.FC<IconProps> = (p) => (
  <Base {...p}><rect x="3.5" y="3.5" width="9" height="9" fill="currentColor" stroke="none" /></Base>
);

export const IconRefresh: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M13 8A5 5 0 1 1 11.4 4.3" />
    <polyline points="11.8,2 12.2,4.8 9.4,5.1" />
  </Base>
);

export const IconCopy: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <rect x="5.5" y="5.5" width="8" height="8" />
    <path d="M10.5 5.5V2.5H2.5V10.5H5.5" />
  </Base>
);

export const IconCheck: React.FC<IconProps> = (p) => (
  <Base {...p}><polyline points="3,8.5 6.5,12 13,4.5" /></Base>
);

export const IconKey: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <circle cx="5.5" cy="8" r="3" />
    <path d="M8.5 8H14V10.5M11.5 8V10" />
  </Base>
);

export const IconEye: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M1.5 8C3 4.8 5.5 3.5 8 3.5C10.5 3.5 13 4.8 14.5 8C13 11.2 10.5 12.5 8 12.5C5.5 12.5 3 11.2 1.5 8Z" />
    <circle cx="8" cy="8" r="1.8" />
  </Base>
);

export const IconEyeOff: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M2 2L14 14" />
    <path d="M6.5 3.7C7 3.6 7.5 3.5 8 3.5C10.5 3.5 13 4.8 14.5 8C13.9 9.3 13 10.4 11.9 11.1" />
    <path d="M9.6 12.2C9.1 12.4 8.5 12.5 8 12.5C5.5 12.5 3 11.2 1.5 8C2.2 6.5 3.3 5.3 4.6 4.5" />
  </Base>
);

export const IconUpload: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M8 11V3" />
    <polyline points="4.5,6.2 8,2.8 11.5,6.2" />
    <path d="M2.5 11.5V13.5H13.5V11.5" />
  </Base>
);

export const IconDownload: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M8 2.5V10.5" />
    <polyline points="4.5,7.3 8,10.8 11.5,7.3" />
    <path d="M2.5 11.5V13.5H13.5V11.5" />
  </Base>
);

export const IconExternal: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M9.5 2.5H13.5V6.5" />
    <path d="M13.5 2.5L7.5 8.5" />
    <path d="M12 9.5V13.5H2.5V4H6.5" />
  </Base>
);

export const IconTrash: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M2.5 4.5H13.5" />
    <path d="M6 4.5V2.5H10V4.5" />
    <path d="M4 4.5L4.7 13.5H11.3L12 4.5" />
  </Base>
);

export const IconEdit: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M10.8 2.5L13.5 5.2L5.5 13.2H2.8V10.5L10.8 2.5Z" />
  </Base>
);

export const IconSearch: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <circle cx="7" cy="7" r="4.2" />
    <path d="M10.2 10.2L13.8 13.8" />
  </Base>
);

export const IconClose: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M3.5 3.5L12.5 12.5M12.5 3.5L3.5 12.5" />
  </Base>
);

export const IconChevron: React.FC<IconProps & { open?: boolean }> = ({ open, ...p }) => (
  <Base {...p}>
    <polyline
      points={open ? '3.5,10 8,5.5 12.5,10' : '3.5,6 8,10.5 12.5,6'}
    />
  </Base>
);

export const IconGlobe: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <circle cx="8" cy="8" r="5.8" />
    <path d="M2.2 8H13.8M8 2.2C9.8 4 10.6 6 10.6 8C10.6 10 9.8 12 8 13.8C6.2 12 5.4 10 5.4 8C5.4 6 6.2 4 8 2.2Z" />
  </Base>
);

export const IconShield: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M8 2L13 4V8.2C13 11 10.9 13 8 14C5.1 13 3 11 3 8.2V4L8 2Z" />
  </Base>
);

export const IconFolder: React.FC<IconProps> = (p) => (
  <Base {...p}>
    <path d="M2 3.5H6.2L7.7 5H14V12.5H2V3.5Z" />
  </Base>
);
