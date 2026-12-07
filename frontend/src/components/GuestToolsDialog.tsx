import { Check, Copy, Disc, Keyboard, Play, RefreshCw, RotateCw } from 'lucide-react'
import React from 'react'
import { I18nKey, t } from '../i18n'
import { Locale, PendingChange, VMDetail, VMStats } from '../types'
import { Button, IconButton } from '../ui/controls'
import { Modal } from '../ui/dialog'
import type { VMAction } from './VMPage'

export const GUEST_TOOLS_TARGET_VERSION = 23
export const LINUX_GUEST_TOOLS_TARGET_VERSION = 24
export const GUEST_TOOLS_INSTALL_CMD = 'sh /Volumes/REIMSTOOLS/Install-Reims-Tools.command'
export const LINUX_GUEST_TOOLS_INSTALL_CMD =
  `sh -c 'd=$(findmnt -rn -o TARGET LABEL=LEMONTOOLS 2>/dev/null | head -n1); [ -n "$d" ] || { d=/tmp/lemontools; mkdir -p "$d" && sudo mount -o ro LABEL=LEMONTOOLS "$d"; }; sh "$d/install.sh"'`

interface Props {
  locale: Locale
  vmName: string
  displayName: string
  state: string
  detail: VMDetail
  stats: VMStats | null
  pending: PendingChange[]
  busyAction?: VMAction
  onClose: () => void
  onAction: (action: VMAction) => void
  onCopy: (text: string) => void
  onTypeText: (text: string) => void
}

export const GuestToolsDialog: React.FC<Props> = ({
  locale, vmName, displayName, state, detail, stats, pending, busyAction, onClose, onAction, onCopy, onTypeText,
}) => {
  const tr = (k: I18nKey, v?: Record<string, string | number>) => t(locale, k, v)
  const isMacOS = !detail.driver_id || detail.driver_id === 'builtin.driver.reims-macos'
  const installCmd = isMacOS ? GUEST_TOOLS_INSTALL_CMD : LINUX_GUEST_TOOLS_INSTALL_CMD
  const running = state === 'running'
  const transitioning = state === 'starting' || state === 'stopping' || state === 'suspending' || state === 'resuming'
  const busy = busyAction !== undefined || transitioning
  const restarting = busyAction === 'restart' || busyAction === 'attachAndRestartGuestTools' || state === 'stopping' || state === 'starting'

  const gtConnected = stats?.guest_tools_connected ?? detail.guest_tools_connected ?? false
  const gtAgentVersion = stats?.guest_tools_agent_version ?? detail.guest_tools_agent_version ?? 0
  const targetVersion = isMacOS ? GUEST_TOOLS_TARGET_VERSION : LINUX_GUEST_TOOLS_TARGET_VERSION
  const needsUpgrade = gtConnected && gtAgentVersion > 0 && gtAgentVersion < targetVersion
  const upToDate = gtConnected && (gtAgentVersion === 0 || gtAgentVersion >= targetVersion)
  const gtAttached = !!detail.guest_tools_attached
  const gtAttachPending = running && pending.some(
    (p) => p.field === 'guest_tools' && (p.to === 'attached' || p.to === 'updated'),
  )
  const diskLiveInRunningVM = running && gtAttached && !gtAttachPending
  const step1Done = gtAttached && !gtAttachPending
  const isUpdate = needsUpgrade || (gtConnected && gtAgentVersion > 0) || !!detail.guest_tools_configured

  const title = tr(isUpdate ? 'gtDialogUpdateTitle' : 'gtDialogInstallTitle')
  const badgeTone: 'ok' | 'warn' | 'idle' = upToDate ? 'ok' : needsUpgrade ? 'warn' : 'idle'
  const badgeText = upToDate
    ? tr('gtDialogConnectedBadge', { ver: gtAgentVersion || targetVersion })
    : needsUpgrade
      ? tr('gtDialogVersionBadge', { cur: gtAgentVersion, target: targetVersion })
      : tr('gtDialogTargetBadge', { target: targetVersion })

  let step1Desc: string
  if (restarting) {
    step1Desc = tr('gtDialogRestarting')
  } else if (gtAttachPending) {
    step1Desc = tr(isMacOS ? 'gtDialogStep1PendingRestart' : 'gtDialogLinuxStep1PendingRestart')
  } else if (diskLiveInRunningVM) {
    step1Desc = tr(isMacOS ? 'gtDialogStep1AttachedLive' : 'gtDialogLinuxStep1AttachedLive')
  } else if (gtAttached && !running) {
    step1Desc = tr(isMacOS ? 'gtDialogStep1AttachedStopped' : 'gtDialogLinuxStep1AttachedStopped')
  } else if (running) {
    step1Desc = tr(isMacOS ? 'gtDialogStep1NotAttachedRunning' : 'gtDialogLinuxStep1NotAttachedRunning')
  } else {
    step1Desc = tr(isMacOS ? 'gtDialogStep1NotAttachedStopped' : 'gtDialogLinuxStep1NotAttachedStopped')
  }

  return (
    <Modal
      title={title}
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

        {upToDate ? (
          <div className="notice notice-ok">
            <span className="notice-main">
              <Check size={15} className="notice-icon" aria-hidden="true" />
              <span className="notice-text">
                <span className="notice-title">{tr('gtDialogUpToDateTitle', { ver: gtAgentVersion || targetVersion })}</span>
                <span className="notice-sub">{tr(isMacOS ? 'gtDialogUpToDateDesc' : 'gtDialogLinuxUpToDateDesc')}</span>
              </span>
            </span>
          </div>
        ) : (
          <ol className="gt-steps">
            <li className={`gt-step${step1Done ? ' is-done' : ''}`}>
              <span className={`gt-step-num${step1Done ? ' is-done' : ''}`} aria-hidden="true">
                {step1Done ? <Check size={12} /> : '1'}
              </span>
              <div className="gt-step-body">
                <div className="gt-step-title">{tr(isMacOS ? 'gtDialogStep1Title' : 'gtDialogLinuxStep1Title')}</div>
                <p className="gt-step-desc">{step1Desc}</p>
                {diskLiveInRunningVM && needsUpgrade && (
                  <div className="gt-step-inline">
                    <span className="hint">{tr('gtDialogStep1RebuildHint')}</span>
                    <div className="hstack">
                      {!isMacOS && (
                        <Button
                          variant="primary"
                          icon={<Disc size={13} aria-hidden="true" />}
                          busy={busyAction === 'attachGuestTools'}
                          disabled={busy}
                          onClick={() => onAction('attachGuestTools')}
                        >
                          {tr('gtDialogAttachLive')}
                        </Button>
                      )}
                      <Button
                        icon={<RefreshCw size={13} aria-hidden="true" />}
                        busy={busyAction === 'attachAndRestartGuestTools'}
                        disabled={busy}
                        onClick={() => onAction('attachAndRestartGuestTools')}
                      >
                        {tr('gtDialogRebuildAndRestart')}
                      </Button>
                    </div>
                  </div>
                )}
              </div>
            </li>

            <li className={`gt-step${!diskLiveInRunningVM ? ' is-muted' : ''}`}>
              <span className="gt-step-num" aria-hidden="true">2</span>
              <div className="gt-step-body">
                <div className="gt-step-title">{tr(isMacOS ? 'gtDialogStep2Title' : 'gtDialogLinuxStep2Title')}</div>
                <p className="gt-step-desc">{tr(isMacOS ? 'gtDialogStep2Desc' : 'gtDialogLinuxStep2Desc')}</p>
                <div className="cmd-line cmd-line-spaced">
                  <code title={installCmd}>{installCmd}</code>
                  <IconButton
                    small
                    label={tr('copy')}
                    icon={<Copy size={13} />}
                    onClick={() => onCopy(installCmd)}
                  />
                  {diskLiveInRunningVM && (
                    <IconButton
                      small
                      label={tr('typeIntoVM')}
                      icon={<Keyboard size={13} />}
                      busy={busyAction === 'type'}
                      disabled={busy}
                      onClick={() => onTypeText(installCmd)}
                    />
                  )}
                </div>
                {diskLiveInRunningVM && (
                  <p className="gt-step-hint">{tr('gtDialogStep2Waiting', { target: targetVersion })}</p>
                )}
              </div>
            </li>
          </ol>
        )}
      </div>

      <div className="dialog-foot">
        <div className="gt-foot-left">
          {gtAttached && (
            <Button
              busy={busyAction === 'detachGuestTools'}
              disabled={busy}
              onClick={() => onAction('detachGuestTools')}
            >
              {tr('detachGuestTools')}
            </Button>
          )}
        </div>
        <div className="gt-foot-right">
          {!upToDate && !gtAttached && running && (
            <>
              <Button
                variant={isMacOS ? 'secondary' : 'primary'}
                icon={<Disc size={13} aria-hidden="true" />}
                busy={busyAction === 'attachGuestTools'}
                disabled={busy}
                onClick={() => onAction('attachGuestTools')}
              >
                {tr(isMacOS ? 'gtDialogAttachOnly' : 'gtDialogAttachLive')}
              </Button>
              <Button
                variant={isMacOS ? 'primary' : 'secondary'}
                icon={<RotateCw size={13} aria-hidden="true" />}
                busy={busyAction === 'attachAndRestartGuestTools'}
                disabled={busy}
                onClick={() => onAction('attachAndRestartGuestTools')}
              >
                {tr('gtDialogAttachAndRestart')}
              </Button>
            </>
          )}
          {!upToDate && !gtAttached && !running && (
            <Button
              variant="primary"
              icon={<Disc size={13} aria-hidden="true" />}
              busy={busyAction === 'attachGuestTools'}
              disabled={busy}
              onClick={() => onAction('attachGuestTools')}
            >
              {tr('attachGuestTools')}
            </Button>
          )}
          {!upToDate && gtAttachPending && (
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
          {!upToDate && gtAttached && !running && !restarting && (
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
          <Button variant={upToDate || diskLiveInRunningVM ? 'primary' : 'secondary'} onClick={onClose}>
            {tr(upToDate ? 'gtDialogDone' : 'close')}
          </Button>
        </div>
      </div>
    </Modal>
  )
}
