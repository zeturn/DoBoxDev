import { useState } from 'react'
import { MessageSquare, Search } from 'lucide-react'
import { relativeTime, type Chat } from './taskView'
import { TextField } from './ui'

export function ChatList({ chats, open }: { chats: Chat[]; open: (id: string) => void }) {
  const [search, setSearch] = useState('')
  const words = search.trim().toLowerCase()
  const found = words ? chats.filter(chat => chat.title.toLowerCase().includes(words)) : chats
  return <section className="ws-chats" aria-label="Chats">
    {chats.length > 8 && <TextField value={search} onChange={setSearch} aria-label="Search chats" placeholder="Search chats" startAdornment={<Search size={15} />} />}
    {found.map(chat => {
      const running = chat.status === 'queued' || chat.status === 'running'
      return <button key={chat.id} type="button" className="ws-chat-row" title={chat.title} onClick={() => open(chat.id)}>
        <MessageSquare size={14} /><span className="ws-truncate">{chat.title}</span>
        {running ? <span className="ws-chat-running">Working</span>
          : <time dateTime={chat.updated_at}>{relativeTime(Date.now() - Date.parse(chat.updated_at))}</time>}
      </button>
    })}
    {!found.length && <p className="ws-task-note">No matching chats</p>}
  </section>
}
