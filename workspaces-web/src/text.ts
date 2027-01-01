import { useLanguage } from '@zeturn/watercolor-workspace'
import { APIError, type Project } from './api'

const zh = {
  accountFallback: '用户', actionsFor: '操作：', allStatuses: '全部状态', cancel: '取消', checkSession: '检查登录状态', close: '关闭',
  create: '创建工作区', delete: '删除', deleteMessage: '“{name}”和其中保存的文件会被永久删除。', deleteTitle: '删除工作区？',
  dismiss: '关闭提示', empty: '还没有工作区', loading: '正在加载…', name: '名称', namePlaceholder: '我的项目', newWorkspace: '新建工作区',
  noMatch: '没有符合条件的工作区', refresh: '刷新', search: '搜索工作区', signIn: '登录', signInFailed: '登录没有完成，请重试。',
  signInWith: '使用 BasaltPass 登录', start: '启动', status: '状态', stop: '停止', stopMessage: '正在运行的进程和 AI 任务会停止。',
  stopTitle: '停止工作区？', tryAgain: '重试', workspaceName: '工作区名称', workspaces: '工作区',
}

const en: typeof zh = {
  accountFallback: 'Account', actionsFor: 'Actions for ', allStatuses: 'All statuses', cancel: 'Cancel', checkSession: 'Check session', close: 'Close',
  create: 'Create workspace', delete: 'Delete', deleteMessage: 'Permanently delete “{name}” and its saved files?', deleteTitle: 'Delete workspace?',
  dismiss: 'Dismiss message', empty: 'No workspaces yet', loading: 'Loading…', name: 'Name', namePlaceholder: 'My project', newWorkspace: 'New workspace',
  noMatch: 'No matching workspaces', refresh: 'Refresh', search: 'Search workspaces', signIn: 'Sign in', signInFailed: 'Sign-in did not finish. Try again.',
  signInWith: 'Continue with BasaltPass', start: 'Start', status: 'Status', stop: 'Stop', stopMessage: 'Running processes and AI tasks will stop.',
  stopTitle: 'Stop workspace?', tryAgain: 'Try again', workspaceName: 'Workspace name', workspaces: 'Workspaces',
}

const states: Record<'zh' | 'en', Record<Project['state'], string>> = {
  zh: { running: '运行中', stopped: '已停止', starting: '启动中', stopping: '停止中', deleting: '删除中' },
  en: { running: 'Running', stopped: 'Stopped', starting: 'Starting', stopping: 'Stopping', deleting: 'Deleting' },
}

const failures: Record<number, string> = {
  0: '无法连接工作区服务，请检查网络后重试。',
  401: '登录已过期，请重新登录。',
  404: '找不到这个工作区。',
  409: '工作区还在启动、已停止或正在删除。',
  429: '工作区数量已到上限，请先删除一个。',
  503: '工作区服务暂时不可用，请稍后再试。',
}

/** The words of the workspace list and the sign-in page. The editor is in English. */
export function useText() {
  const language = useLanguage()
  return {
    t: language === 'zh' ? zh : en,
    states: states[language],
    /** The server explains failures in English. */
    failure(error: unknown) {
      const known = language === 'zh' && error instanceof APIError ? failures[error.status] : undefined
      return known ?? (error as Error).message
    },
  }
}
