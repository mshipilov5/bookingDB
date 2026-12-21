"use strict";

const $ = id => document.getElementById(id);
let profile = null, catalog = [];
const form = document.querySelector("#search-form");
const dateInput = document.querySelector("#booking-date");
const startsAtInput = document.querySelector("#starts-at");
const endsAtInput = document.querySelector("#ends-at");
const searchButton = form.querySelector("button");
const slotError = document.querySelector("#slot-error");
const attendeesInput = document.querySelector("#attendees");
const roomList = document.querySelector("#room-list");
const roomsStatus = document.querySelector("#rooms-status");
const roomCount = document.querySelector("#room-count");
const bookingList = document.querySelector("#booking-list");
const bookingsStatus = document.querySelector("#bookings-status");
const bookingsUser = document.querySelector("#bookings-user");
const notice = document.querySelector("#notice");
const roomTemplate = document.querySelector("#room-template");
const bookingTemplate = document.querySelector("#booking-template");
const adminSection = document.querySelector("#admin");
const adminLink = document.querySelector("#admin-link");
const adminForm = document.querySelector("#admin-form");
const adminNotice = document.querySelector("#admin-notice");
const adminStatus = document.querySelector("#admin-status");
const adminRoomList = document.querySelector("#admin-room-list");
const adminRoomTemplate = document.querySelector("#admin-room-template");

const moscow = "Europe/Moscow";
const opening = startsAtInput.min;
const closing = endsAtInput.max;
const bookingFormat = new Intl.DateTimeFormat("ru-RU", {
  timeZone: moscow, day: "numeric", month: "short", hour: "2-digit", minute: "2-digit",
});

let roomRequest = 0;
let bookingRequest = 0;
let adminRoomRequest = 0;
let filtersApplied = false;

async function request(path, { method = "GET", data } = {}) {
  const headers = {};

  if (data) headers["Content-Type"] = "application/json";

  const response = await fetch(path, { method, headers, body: JSON.stringify(data) });
  if (response.status === 204) return;
  const payload = await response.json().catch(() => null);
  if (!response.ok) {
    const error = new Error(payload?.error || "Не удалось выполнить запрос.");
    error.status = response.status;
    throw error;
  }
  return payload;
}

function moscowClock() {
  const iso = new Date(Date.now() + 3 * 3600000).toISOString();
  return { today: iso.slice(0, 10), time: iso.slice(11, 16) };
}

function timeFromMinutes(minutes) {
  const hour = String(Math.floor(minutes / 60)).padStart(2, "0");
  return hour + ":" + String(minutes % 60).padStart(2, "0");
}

function defaultSlot() {
  const { today, time } = moscowClock();
  const day = new Date(today + "T00:00:00Z");
  const [hours, minutes] = time.split(":").map(Number);
  let start = Math.max(8 * 60, (hours + 1) * 60);
  if (hours === 18) start = hours * 60 + minutes + 1;
  if (start >= 19 * 60) {
    day.setUTCDate(day.getUTCDate() + 1);
    start = 8 * 60;
  }
  if (day.getUTCDay() === 0) {
    day.setUTCDate(day.getUTCDate() + 1);
    start = 8 * 60;
  }
  dateInput.value = day.toISOString().slice(0, 10);
  startsAtInput.value = timeFromMinutes(start);
  endsAtInput.value = timeFromMinutes(Math.min(start + 60, 19 * 60));
}

function validateSlot() {
  const { today, time } = moscowClock();
  const date = dateInput.value;
  const start = startsAtInput.value;
  const end = endsAtInput.value;
  dateInput.min = today;
  let message = "";
  if (date && date < today) {
    message = "Выберите сегодняшнюю или будущую дату.";
  } else if (dateInput.valueAsDate?.getUTCDay() === 0) {
    message = "По воскресеньям аудитории закрыты. Выберите другой день.";
  } else if (date === today && time >= startsAtInput.max) {
    message = "На сегодня время для бронирования закончилось. Выберите другой день.";
  }
  startsAtInput.disabled = endsAtInput.disabled = Boolean(message);
  if (!message && start && end) {
    if (start < opening || start >= closing || end > closing) {
      message = "Выберите время с 08:00 до 19:00 по Москве.";
    } else if (date === today && start <= time) {
      message = "Выберите время начала в будущем.";
    } else if (end <= start) {
      message = "Окончание должно быть позже начала.";
    }
  }
  slotError.textContent = message;
  slotError.hidden = !message;
  searchButton.disabled = Boolean(message);
  return !message;
}

function readFilters() {
  const day = dateInput.value + "T";
  return {
    startsAt: day + startsAtInput.value + ":00+03:00",
    endsAt: day + endsAtInput.value + ":00+03:00",
    attendees: attendeesInput.valueAsNumber,
  };
}

function showNotice(message = "", error = false) {
  setNotice(notice, message, error);
}

function setNotice(element, message = "", error = false) {
  element.textContent = message;
  element.hidden = !message;
  element.classList.toggle("notice-error", error);
}

const seatWords = new Intl.PluralRules("ru-RU");
function seats(amount) {
  const noun = { one: "место", few: "места", many: "мест", other: "места" };
  return amount + " " + noun[seatWords.select(amount)];
}

function clearRooms(message) {
  roomList.replaceChildren();
  roomCount.hidden = true;
  roomsStatus.hidden = false;
  roomsStatus.textContent = message;
}

async function loadRooms(filters = readFilters()) {
  const current = ++roomRequest;
  clearRooms("Ищем свободные аудитории…");
  try {
    const query = new URLSearchParams({...filters, building: $("building").value});
    for (const x of $("filters").querySelectorAll(":checked")) query.append("equipment", x.value);
    const rooms = await request("/api/rooms?" + query);
    if (current !== roomRequest) return;
    if (rooms.length === 0) {
      clearRooms("На это время подходящих аудиторий нет.");
      return;
    }

    roomsStatus.hidden = true;
    roomCount.textContent = rooms.length;
    roomCount.hidden = false;
    for (const room of rooms) {
      const card = roomTemplate.content.cloneNode(true);
      card.querySelector(".room-number").textContent = room.number;
      card.querySelector(".room-name").textContent = "Аудитория " + room.number;
      card.querySelector(".room-building").textContent = room.building;
      card.querySelector(".equipment").textContent = (room.equipment || []).map(x => x.name + " × " + x.quantity).join(" · ");
      card.querySelector(".room-capacity").textContent = seats(room.capacity);
      const button = card.querySelector("button");
      button.setAttribute("aria-label", "Забронировать аудиторию " + room.number);
      button.addEventListener("click", () => bookRoom(room, filters, button));
      roomList.append(card);
    }
  } catch (error) {
    if (current === roomRequest) clearRooms(error.message);
  }
}

async function loadBookings() {
  const user = profile?.id;
  const current = ++bookingRequest;
  bookingList.replaceChildren();
  bookingsUser.textContent = user ? profile.name : "";
  bookingsStatus.textContent = "Загружаем брони…";
  bookingsStatus.hidden = false;
  try {
    const bookings = await request("/api/bookings", { user });
    if (current !== bookingRequest) return;
    if (bookings.length === 0) {
      bookingsStatus.textContent = "У этого профиля пока нет броней.";
      return;
    }

    bookingsStatus.hidden = true;
    for (const booking of bookings) {
      const row = bookingTemplate.content.cloneNode(true);
      row.querySelector(".booking-name").textContent =
        "Аудитория " + booking.room.number + " · " + booking.room.building;
      const start = new Date(booking.startsAt);
      const end = new Date(booking.endsAt);
      row.querySelector(".booking-time").textContent = bookingFormat.formatRange(start, end);
      const state = row.querySelector(".booking-state");
      state.textContent = booking.cancelledAt ? "Отменена" : "Забронирована";
      state.classList.toggle("inactive", Boolean(booking.cancelledAt));
      const button = row.querySelector("button");
      button.hidden = Boolean(booking.cancelledAt);
      button.setAttribute("aria-label", "Отменить бронь №" + booking.id);
      button.addEventListener("click", () => cancelBooking(booking.id, user, button));
      bookingList.append(row);
    }
  } catch (error) {
    if (current === bookingRequest) bookingsStatus.textContent = error.message;
  }
}

async function bookRoom(room, filters, button) {
  const user = profile?.id;
  if (!user) {
    showNotice("Войдите или зарегистрируйтесь в начале страницы.", true);
    return;
  }
  const shownResults = roomRequest;
  button.disabled = true;
  showNotice();
  try {
    await request("/api/bookings", { method: "POST", data: { ...filters, roomId: room.id }, user });
    showNotice("Аудитория " + room.number + " забронирована.");
    if (shownResults === roomRequest) loadRooms(filters);
    if (user === profile?.id) loadBookings();
    if (profile.role === "admin") journal();
  } catch (error) {
    showNotice(error.message, true);
    if ([404, 409].includes(error.status) && shownResults === roomRequest) loadRooms(filters);
  } finally {
    button.disabled = false;
  }
}

function updateProfile() {
  const isAdmin = profile?.role === "admin";
  adminSection.hidden = !isAdmin;
  adminLink.hidden = !isAdmin;
  setNotice(adminNotice);
  adminRoomRequest++;
  adminRoomList.replaceChildren();
  if (isAdmin) {loadAdminRooms(profile.id); journal();}
  return loadBookings();
}

async function loadAdminRooms(user) {
  const current = ++adminRoomRequest;
  adminRoomList.replaceChildren();
  adminStatus.textContent = "Загружаем аудитории…";
  adminStatus.hidden = false;
  try {
    const rooms = await request("/api/admin/rooms", { user });
    if (current !== adminRoomRequest) return;
    if (rooms.length === 0) {
      adminStatus.textContent = "Аудиторий пока нет.";
      return;
    }

    adminStatus.hidden = true;
    for (const room of rooms) {
      const row = adminRoomTemplate.content.cloneNode(true);
      const name = "Аудитория " + room.number + " · " + room.building;
      row.querySelector(".room-name").textContent = name;
      row.querySelector(".room-capacity").textContent = seats(room.capacity);
      const button = row.querySelector("button");
      button.setAttribute("aria-label", "Удалить: " + name);
      button.addEventListener("click", () => {
        if (window.confirm("Удалить аудиторию " + room.number + " (" + room.building + ")? Существующие брони сохранятся.")) {
          changeRooms({
            path: "/api/admin/rooms/" + room.id, method: "DELETE", user, button,
            success: "Аудитория удалена из каталога.",
          });
        }
      });
      const details = document.createElement("details");
      details.innerHTML = '<summary>Оборудование</summary><form><div class="choices"></div><button class="button button-outline">Сохранить</button></form>';
      const fields = details.querySelector(".choices");
      gearInputs(fields, room.equipment);
      details.querySelector("form").onsubmit = e => {
        e.preventDefault();
        changeRooms({path: "/api/admin/rooms/" + room.id + "/equipment", method:"PUT", user,
          button: e.submitter, data: {equipment: quantities(fields)}, success:"Оборудование обновлено."});
      };
      row.querySelector(".booking-details").append(details);
      adminRoomList.append(row);
    }
  } catch (error) {
    if (current === adminRoomRequest) adminStatus.textContent = error.message;
  }
}

async function changeRooms({ path, method, data, user, button, success }) {
  button.disabled = true;
  setNotice(adminNotice);
  try {
    await request(path, { method, data, user });
    if (profile?.id === user) {
      if (method === "POST") adminForm.reset();
      setNotice(adminNotice, success);
      await loadCatalog();
      loadAdminRooms(user);
      journal();
    }
    if (filtersApplied) loadRooms();
  } catch (error) {
    if (profile?.id === user) {
      setNotice(adminNotice, error.message, true);
      if (error.status === 404) loadAdminRooms(user);
    }
  } finally {
    button.disabled = false;
  }
}

adminForm.addEventListener("submit", (event) => {
  event.preventDefault();
  const { building, number, capacity } = adminForm.elements;
  changeRooms({
    path: "/api/admin/rooms",
    method: "POST",
    data: { building: building.value, number: number.value, capacity: capacity.valueAsNumber, equipment: quantities($("new-gear")) },
    user: profile?.id,
    button: event.submitter || adminForm.querySelector("button"),
    success: "Аудитория добавлена.",
  });
});

async function cancelBooking(id, user, button) {
  const shownResults = roomRequest;
  button.disabled = true;
  showNotice();
  try {
    await request("/api/bookings/" + id + "/cancel", { method: "POST", user });
    showNotice("Бронь отменена. Интервал снова доступен.");
    if (shownResults === roomRequest && filtersApplied) loadRooms();
    if (user === profile?.id) loadBookings();
    if (profile.role === "admin") journal();
  } catch (error) {
    showNotice(error.message, true);
  } finally {
    button.disabled = false;
  }
}

form.addEventListener("submit", (event) => {
  event.preventDefault();
  if (!validateSlot()) return;
  showNotice();
  filtersApplied = true;
  loadRooms();
});

form.addEventListener("input", () => {
  roomRequest++;
  filtersApplied = false;
  showNotice();
  const valid = validateSlot();
  clearRooms("Нажмите «Найти свободные», чтобы применить параметры поиска.");
  roomsStatus.hidden = !valid;
});

function gearInputs(container, items = []) {
  container.replaceChildren();
  for (const item of catalog) {
    const label = document.createElement("label");
    const input = document.createElement("input");
    input.type = "number";
    input.min = 0;
    input.max = 10000;
    input.dataset.id = item.ID;
    input.defaultValue = items?.find(x => x.id === item.ID)?.quantity ?? 0;
    label.append(item.Name, input);
    container.append(label);
  }
}
function quantities(container) {
  return [...container.querySelectorAll("input")].filter(x => x.valueAsNumber > 0)
    .map(x => ({id: Number(x.dataset.id), quantity: x.valueAsNumber}));
}
async function loadCatalog() {
  const {buildings, items} = await request("/api/catalog");
  const select = $("building"), prior = select.value;
  select.replaceChildren(new Option("Все корпуса", ""), ...buildings.map(b => new Option(b,b)));
  if (buildings.includes(prior)) select.value = prior;
  if (catalog.length) return;
  catalog = items;
  gearInputs($("new-gear"));
  for (const item of items) {
    const label = document.createElement("label");
    const input = document.createElement("input");
    input.type = "checkbox";
    input.value = item.ID;
    label.append(input, item.Name);
    $("filters").append(label);
  }
}
async function journal() {
  const root = $("journal");
  try {
    const rows = await request("/api/admin/journal");
    root.textContent = rows.length ? "" : "Пока нет изменений.";
    for (const row of rows) {
      const details = document.createElement("details");
      const summary = document.createElement("summary");
      const before = JSON.parse(row.OldData || "null"), after = JSON.parse(row.NewData || "null");
      const item = after || before;
      const title = row.TableName === "rooms" ? "Аудитория " + item.number :
        row.TableName === "bookings" ? "Бронь №" + item.id : "Оснащение аудитории ID " + item.room_id;
      const action = row.Action === "INSERT" ? "Добавление" : row.Action === "DELETE" || after?.deleted_at ?
        "Удаление" : after?.cancelled_at ? "Отмена" : "Изменение";
      summary.textContent = [new Date(row.CreatedAt).toLocaleString("ru-RU",{timeZone:moscow}),row.Actor,action,title].join(" · ");
      const data = document.createElement("pre");
      data.textContent = JSON.stringify({"До":before,"После":after},null,2);
      details.append(summary,data);
      root.append(details);
    }
  } catch(e) {root.textContent = e.message;}
}
$("refresh").onclick = journal;
$("auth").onsubmit = async e => {
  e.preventDefault();
  const inputs = e.target.elements;
  const data = {name: inputs.login.value, password: inputs.password.value};
  try {
    await request("/api/" + (e.submitter?.value || "login"), {method:"POST",data});
    location.reload();
  } catch(err) {setNotice($("auth-error"),err.message,true);}
};
$("logout").onclick = async () => {
  try {await request("/api/logout",{method:"POST"}); location.replace("/");}
  catch(e) {showNotice(e.message,true);}
};
async function start() {
  defaultSlot();
  try {
    await loadCatalog();
    try {profile = await request("/api/me");} catch(e) {if (e.status !== 401) throw e;}
    $("auth").hidden = !!profile;
    $("logout").hidden = !profile;
    $("who").textContent = profile?.name || "Гость";
    if (profile) updateProfile();
    else bookingsStatus.textContent = "Войдите, чтобы просмотреть брони.";
    filtersApplied = validateSlot();
    if (filtersApplied) loadRooms();
  } catch(e) {clearRooms(e.message);}
}
start();
