package main

import (
	"encoding/json"
	"net/http"
	"testing"
)

func TestChristmasChecklist(t *testing.T) {
	a := testApp(t)
	hash, err := passwordHash("checklist-test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = a.db.Exec("INSERT INTO users(username,password) VALUES ('alice',?),('bob',?)", hash, hash); err != nil {
		t.Fatal(err)
	}
	h := a.handler(t.TempDir())
	login := func(name string) *http.Cookie {
		return sessionFrom(t, request(t, h, "POST", "/api/auth/login", `{"username":"`+name+`","password":"checklist-test"}`, nil, 204))
	}
	alice, bob := login("alice"), login("bob")
	const base = "/api/checklist/"
	read := func(year string, user *http.Cookie) []checklistTask {
		t.Helper()
		var tasks []checklistTask
		if err := json.Unmarshal(request(t, h, "GET", base+year, "", user, 200).Body.Bytes(), &tasks); err != nil {
			t.Fatal(err)
		}
		return tasks
	}
	request(t, h, "GET", base+"2026", "", nil, 401)
	request(t, h, "GET", base+"10000", "", alice, 400)
	request(t, h, "POST", base+"2026", `{"name":" ","yearly":true}`, alice, 400)
	request(t, h, "POST", base+"2026", `{"name":"Lights"}`, alice, 400)
	request(t, h, "POST", base+"2026", `{"name":" Lights ","yearly":true}`, alice, 201)
	request(t, h, "POST", base+"2026", `{"name":"Buy tree","yearly":false}`, alice, 201)
	const done = `{"done":true}`
	request(t, h, "PUT", base+"2026/1", done, bob, 404)
	request(t, h, "DELETE", base+"2026/1", "", bob, 404)
	request(t, h, "PUT", base+"2025/1", done, alice, 404)
	request(t, h, "PUT", base+"2027/2", done, alice, 404)
	request(t, h, "PUT", base+"2026/1", done, alice, 204)
	request(t, h, "PUT", base+"2026/2", done, alice, 204)
	if len(read("2026", bob)) != 0 || len(read("2025", alice)) != 0 {
		t.Fatal("task visible outside owner or start year")
	}
	if tasks := read("2027", alice); len(tasks) != 1 || !tasks[0].Yearly || tasks[0].Done || tasks[0].Name != "Lights" {
		t.Fatalf("yearly refresh: %+v", tasks)
	}
	request(t, h, "PUT", base+"2027/1", done, alice, 204)
	request(t, h, "PUT", base+"2027/1", `{"done":false}`, alice, 204)
	if read("2027", alice)[0].Done {
		t.Fatal("failed to uncheck")
	}
	request(t, h, "DELETE", base+"2027/1", "", alice, 204)
	if len(read("2027", alice)) != 0 || len(read("2030", alice)) != 0 {
		t.Fatal("retired task still active")
	}
	if tasks := read("2026", alice); len(tasks) != 2 || !tasks[0].Done || !tasks[1].Done || tasks[1].Yearly {
		t.Fatalf("lost history: %+v", tasks)
	}
	request(t, h, "DELETE", base+"2026/2", "", alice, 204)
	if len(read("2026", alice)) != 1 {
		t.Fatal("one-time deletion failed")
	}
}
