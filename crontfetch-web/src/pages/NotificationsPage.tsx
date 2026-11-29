import TelegramConnect from '../components/TelegramConnect'

function NotificationsPage() {
  return (
    <section className="dashboard">
      <div className="container">
        <div className="dashboard__header">
          <h1>Notifications</h1>
          <p>Choose where your job alerts go.</p>
        </div>
        <TelegramConnect />
      </div>
    </section>
  )
}

export default NotificationsPage
