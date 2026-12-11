import React from 'react';

interface Props {
  src?: string;
  className?: string;
  style?: React.CSSProperties;
  onError?: React.ReactEventHandler<HTMLImageElement>;
}

export default function TemplateLogoImage({ src, className, style, onError }: Props) {
  if (!src?.endsWith('/image/template-logos/categraf.png')) {
    return <img src={src} alt='' className={className} style={style} onError={onError} />;
  }

  return (
    <span className={className ? `categraf-logo ${className}` : 'categraf-logo'} style={style}>
      <span className='categraf-logo-artwork'>
        <img src={src} alt='' onError={onError} />
        <img src={src} alt='' className='categraf-logo-paw' />
      </span>
    </span>
  );
}
