import { useEffect, useRef, useState } from 'react'
import type { WorkshopClient } from '../api'

interface SignedImageProps {
  client: WorkshopClient
  path: string
  alt: string
  className?: string
  refreshNonce?: number
  fallbackTitle?: string
  fallbackSubtitle?: string
}

export function SignedImage({
  client,
  path,
  alt,
  className = '',
  refreshNonce = 0,
  fallbackTitle,
  fallbackSubtitle,
}: SignedImageProps) {
  const [src, setSrc] = useState('')
  const [failed, setFailed] = useState(false)
  const retriedRef = useRef(false)
  const genRef = useRef(0)

  useEffect(() => {
    const gen = ++genRef.current
    retriedRef.current = false
    setFailed(false)
    setSrc('')
    if (!path) {
      setFailed(true)
      return
    }
    client
      .getSignedUrl(path, refreshNonce > 0)
      .then(url => {
        if (gen !== genRef.current) return
        if (url) {
          setSrc(url)
        } else {
          setFailed(true)
        }
      })
      .catch(() => {
        if (gen === genRef.current) setFailed(true)
      })
    return () => {
      genRef.current += 1
    }
  }, [client, path, refreshNonce])

  const handleError = () => {
    const gen = genRef.current
    if (!path) {
      setFailed(true)
      return
    }
    if (retriedRef.current) {
      setFailed(true)
      return
    }
    retriedRef.current = true
    client
      .getSignedUrl(path, true)
      .then(url => {
        if (gen !== genRef.current) return
        if (url) setSrc(url)
        else setFailed(true)
      })
      .catch(() => {
        if (gen === genRef.current) setFailed(true)
      })
  }

  if (failed || !src) {
    return (
      <div className="flex h-full w-full flex-col items-center justify-center gap-1 bg-[var(--surface-recessed)] p-3 text-center">
        <span className="text-xs font-medium text-[var(--fg-secondary)] truncate max-w-full">
          {fallbackTitle || alt}
        </span>
        {fallbackSubtitle && (
          <span className="text-xs text-[var(--fg-muted)] truncate max-w-full">{fallbackSubtitle}</span>
        )}
      </div>
    )
  }

  return (
    <img
      src={src}
      alt={alt}
      loading="lazy"
      onError={handleError}
      className={className || 'h-full w-full object-cover'}
    />
  )
}
