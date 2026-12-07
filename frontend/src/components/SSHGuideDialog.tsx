import { Activity, Check, Copy, Keyboard, Play, RotateCw, Terminal } from 'lucide-react'
import React, { useEffect, useRef } from 'react'
import { I18nKey, t } from '../i18n'
import { LINUX_ENABLE_SSH_CMD, MACOS_ENABLE_SSH_CMD } from '../lib/format'
import { Locale, PendingChange, SSHProbeResult } from '../types'
import { Button, IconButton } from '../ui/controls'
import { Modal } from '../ui/dialog'
import type { VMAction } from './VMPage'

interface Props {
  locale: Locale
  vmName: string
  displayName: string
  isMacOS?: boolean
  state: string
  networkOn: boolean
  sshPort: number
  sshCommandText: string
  sshProbe: SSHProbeResult | null
  sshProbeBusy: boolean
  pending: PendingChange[]
  busyAction?: VMAction
  onClose: () => void
  onAction: (action: VMAction) => void
  onCheckSSH: (quiet?: boolean) => void
  onOpenTerminal: () => void
  onCopy: (text: string) => void
  onTypeText: (text: string) => void
}

export const SSHGuideDialog: React.FC<Props> = ({
  locale, vmName, displayName, isMacOS = true, state, networkOn, sshPort, sshCommandText, sshProbe, sshProbeBusy,
  pending, busyAction, onClose, onAction, onCheckSSH, onOpenTerminal, onCopy, onTypeText,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const enableCmd = isMacOS ? MACOS_ENABLE_SSH_CMD : LINUX_ENABLE_SSH_CMD
  const running = state === 'running'
  const transitioning = state === 'starting' || state === 'stopping' || state === 'suspending' || state === 'resuming'
  const busy = busyAction !== undefined || transitioning
  const restarting = busyAction === 'restart' || state === 'stopping' || state === 'starting'

  const sshPendingRestart = running && pending.some((p) => p.field === 'ssh_port' || p.field === 'network')
  const ready = running && networkOn && !sshPendingRestart && sshProbe?.status === 'ready'
  const portNeedsRestart = running && networkOn && (sshPendingRestart || sshProbe?.status === 'port_closed')
  const step1Done = running && networkOn && !portNeedsRestart

  const checkRef = useRef(onCheckSSH)
  checkRef.current = onCheckSSH
  // Auto re-probe quietly every 3 s while the dialog is open waiting for macOS sshd.
  useEffect(() => {
    if (!step1Done || ready) return
    const timer = window.setInterval(() => {
      if (!document.hidden) checkRef.current(true)
    }, 3000)
    return () => window.clearInterval(timer)
  }, [step1Done, ready])

  let badgeTone: 'ok' | 'warn' | 'err' | 'idle' = 'idle'
  let badgeText: string
  if (ready) {
    badgeTone = 'ok'
    badgeText = tr('sshDialogReadyBadge', { banner: sshProbe?.banner || 'SSH-2.0' })
  } else if (!networkOn) {
    badgeTone = 'warn'
    badgeText = tr('sshDialogNetOffBadge')
  } else if (!running) {
    badgeTone = 'idle'
    badgeText = tr('sshDialogStoppedBadge')
  } else if (sshPendingRestart) {
    badgeTone = 'warn'
    badgeText = tr('sshDialogPendingRestartBadge', { port: sshPort })
  } else if (sshProbe?.status === 'port_closed') {
    badgeTone = 'err'
    badgeText = tr('sshDialogPortClosedBadge', { port: sshProbe.port || sshPort })
  } else if (sshProbe?.status === 'guest_ssh_disabled') {
    badgeTone = 'err'
    badgeText = tr(isMacOS ? 'sshDialogGuestOffBadge' : 'sshDialogLinuxGuestOffBadge')
  } else {
    badgeTone = 'idle'
    badgeText = tr('sshStatusPending')
  }

  let step1Desc: string
  if (restarting) {
    step1Desc = tr('gtDialogRestarting')
  } else if (!networkOn) {
    step1Desc = tr('sshDialogStep1NetOff')
  } else if (!running) {
    step1Desc = tr(isMacOS ? 'sshDialogStep1Stopped' : 'sshDialogLinuxStep1Stopped', { port: sshPort })
  } else if (portNeedsRestart) {
    step1Desc = tr(isMacOS ? 'sshDialogStep1Restart' : 'sshDialogLinuxStep1Restart', { port: sshPort })
  } else {
    step1Desc = tr(isMacOS ? 'sshDialogStep1Ready' : 'sshDialogLinuxStep1Ready', { port: sshPort })
  }

  return (
    <Modal
      title={tr(isMacOS ? 'sshDialogTitle' : 'sshDialogLinuxTitle')}
      subtitle={displayName || vmName}
      closeLabel={tr('close')}
      className="gt-dialog"
      onClose={onClose}
    >
      <div className="dialog-body">
        <div className="gt-status-bar">
          <span className={`conn-status is-${badgeTone}`}>
            <span className="conn-status-dot" aria-hidden="true" />
            {badgeText}
          </span>
        </div>

        {ready ? (
          <>
            <div className="notice notice-ok">
              <span className="notice-main">
                <Check size={15} className="notice-icon" aria-hidden="true" />
                <span className="notice-text">
                  <span className="notice-title">{tr('sshDialogReadyTitle', { port: sshPort })}</span>
                  <span className="notice-sub">{tr('sshDialogReadyDesc')}</span>
                </span>
              </span>
            </div>
            <div className="cmd-line">
              <code title={sshCommandText}>{sshCommandText}</code>
              <IconButton
                small
                label={tr('copy')}
                icon={<Copy size={13} />}
                onClick={() => onCopy(sshCommandText)}
              />
            </div>
          </>
        ) : (
          <ol className="gt-steps">
            <li className={`gt-step${step1Done ? ' is-done' : ''}`}>
              <span className={`gt-step-num${step1Done ? ' is-done' : ''}`} aria-hidden="true">
                {step1Done ? <Check size={12} /> : '1'}
              </span>
              <div className="gt-step-body">
                <div className="gt-step-title">{tr('sshDialogStep1Title')}</div>
                <p className="gt-step-desc">{step1Desc}</p>
              </div>
            </li>

            <li className={`gt-step${!step1Done ? ' is-muted' : ''}`}>
              <span className="gt-step-num" aria-hidden="true">2</span>
              <div className="gt-step-body">
                <div className="gt-step-title">{tr(isMacOS ? 'sshDialogStep2Title' : 'sshDialogLinuxStep2Title')}</div>
                <p className="gt-step-desc">{tr(isMacOS ? 'sshDialogStep2Desc' : 'sshDialogLinuxStep2Desc')}</p>
                <div className="cmd-line cmd-line-spaced">
                  <code title={enableCmd}>{enableCmd}</code>
                  <IconButton
                    small
                    label={tr('copy')}
                    icon={<Copy size={13} />}
                    onClick={() => onCopy(enableCmd)}
                  />
                  {step1Done && (
                    <IconButton
                      small
                      label={tr('typeIntoVM')}
                      icon={<Keyboard size={13} />}
                      busy={busyAction === 'type'}
                      disabled={busy}
                      onClick={() => onTypeText(enableCmd)}
                    />
                  )}
                </div>
                <p className="gt-step-hint">{tr(isMacOS ? 'sshDialogStep2GuiHint' : 'sshDialogLinuxStep2GuiHint')}</p>
                {step1Done && (
                  <p className="gt-step-hint">{tr('sshDialogStep2Waiting')}</p>
                )}
              </div>
            </li>
          </ol>
        )}
      </div>

      <div className="dialog-foot">
        <div className="gt-foot-left">
          {running && networkOn && !sshPendingRestart && (
            <Button
              icon={<Activity size={13} aria-hidden="true" />}
              busy={sshProbeBusy}
              disabled={busy}
              onClick={() => onCheckSSH(false)}
            >
              {tr('sshDialogCheckNow')}
            </Button>
          )}
        </div>
        <div className="gt-foot-right">
          {ready && (
            <Button
              variant="primary"
              icon={<Terminal size={13} aria-hidden="true" />}
              onClick={() => { onOpenTerminal(); onClose() }}
            >
              {tr('sshDialogOpenTerminal')}
            </Button>
          )}
          {!ready && !running && networkOn && !restarting && (
            <Button
              variant="primary"
              icon={<Play size={13} aria-hidden="true" />}
              busy={busyAction === 'start'}
              disabled={busy}
              onClick={() => onAction('start')}
            >
              {tr('gtDialogStartNow')}
            </Button>
          )}
          {!ready && portNeedsRestart && (
            <Button
              variant="primary"
              icon={<RotateCw size={13} aria-hidden="true" />}
              busy={busyAction === 'restart' || restarting}
              disabled={busy}
              onClick={() => onAction('restart')}
            >
              {tr('gtDialogRestartNow')}
            </Button>
          )}
          <Button variant={ready ? 'secondary' : step1Done ? 'primary' : 'secondary'} onClick={onClose}>
            {tr(ready ? 'gtDialogDone' : 'close')}
          </Button>
        </div>
      </div>
    </Modal>
  )
}
