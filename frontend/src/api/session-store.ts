export interface AuthenticatedUser {
  id: string;
  email: string;
}

export interface StoredSession {
  id: "current";
  sessionId: string;
  refreshToken: string;
  user: AuthenticatedUser;
}

export interface DeviceIdentity {
  id: string;
  userId: string;
  privateKey: CryptoKey;
  identityKeyPublic: string;
  encryptionPrivateKey: CryptoKey;
  encryptionKeyPublic: string;
  identityVersion?: 2;
  deviceId?: string;
  registrationId: number;
  deviceName: string;
}

export interface PeerKeyTrust {
  id: string;
  conversationId: string;
  userId: string;
  deviceId: string;
  identityFingerprint: string;
  encryptionFingerprint: string;
}

const databaseName = "relay-auth";
const storeName = "records";
const databaseVersion = 1;

function openDatabase(): Promise<IDBDatabase> {
  return new Promise((resolve, reject) => {
    const request = indexedDB.open(databaseName, databaseVersion);
    request.onupgradeneeded = () => {
      if (!request.result.objectStoreNames.contains(storeName)) {
        request.result.createObjectStore(storeName, { keyPath: "id" });
      }
    };
    request.onsuccess = () => resolve(request.result);
    request.onerror = () => reject(new Error("Could not open browser session storage."));
    request.onblocked = () => reject(new Error("Browser session storage is blocked."));
  });
}

async function readRecord<T>(id: string): Promise<T | undefined> {
  const database = await openDatabase();
  return new Promise((resolve, reject) => {
    const transaction = database.transaction(storeName, "readonly");
    const request = transaction.objectStore(storeName).get(id);
    request.onsuccess = () => resolve(request.result as T | undefined);
    request.onerror = () => reject(new Error("Could not read browser session storage."));
    transaction.onabort = () => reject(new Error("Could not read browser session storage."));
    transaction.oncomplete = () => database.close();
  });
}

async function writeRecord<T extends { id: string }>(record: T): Promise<void> {
  const database = await openDatabase();
  return new Promise((resolve, reject) => {
    const transaction = database.transaction(storeName, "readwrite");
    transaction.objectStore(storeName).put(record);
    transaction.oncomplete = () => {
      database.close();
      resolve();
    };
    transaction.onerror = () => reject(new Error("Could not update browser session storage."));
    transaction.onabort = () => reject(new Error("Could not update browser session storage."));
  });
}

async function deleteRecord(id: string): Promise<void> {
  const database = await openDatabase();
  return new Promise((resolve, reject) => {
    const transaction = database.transaction(storeName, "readwrite");
    transaction.objectStore(storeName).delete(id);
    transaction.oncomplete = () => {
      database.close();
      resolve();
    };
    transaction.onerror = () => reject(new Error("Could not clear browser session storage."));
    transaction.onabort = () => reject(new Error("Could not clear browser session storage."));
  });
}

export async function getCurrentSession(): Promise<StoredSession | undefined> {
  const session = await readRecord<StoredSession>("current");
  if (
    session &&
    (session.id !== "current" ||
      !session.sessionId ||
      !session.refreshToken ||
      !session.user?.id ||
      !session.user.email)
  ) {
    throw new Error("The saved browser session is invalid.");
  }
  return session;
}

export function saveCurrentSession(session: StoredSession): Promise<void> {
  return writeRecord(session);
}

export function clearCurrentSession(): Promise<void> {
  return deleteRecord("current");
}

export async function getDeviceIdentity(userId: string): Promise<DeviceIdentity | undefined> {
  return readRecord<DeviceIdentity>(`device:${userId}`);
}

export function saveDeviceIdentity(identity: DeviceIdentity): Promise<void> {
  return writeRecord(identity);
}

export async function getPeerKeyTrust(
  conversationId: string,
  userId: string,
): Promise<PeerKeyTrust | undefined> {
  return readRecord<PeerKeyTrust>(`trust:${conversationId}:${userId}`);
}

export function savePeerKeyTrust(trust: PeerKeyTrust): Promise<void> {
  return writeRecord(trust);
}
