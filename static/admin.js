(function () {
  "use strict";
  var form = document.getElementById("admin-form");
  if (!form) {
    return;
  }
  var tokenInput = document.getElementById("admin-token");
  var status = document.getElementById("admin-status");
  if (!tokenInput) {
    return;
  }

  function setStatus(text) {
    if (status) {
      status.textContent = text;
    }
  }

  function removeArticle(id) {
    var article = document.getElementById("m-" + id);
    if (!article) {
      return;
    }
    var section = article.parentNode;
    section.removeChild(article);
    if (section.querySelectorAll("article.message").length === 0) {
      var empty = document.createElement("p");
      empty.className = "empty";
      empty.textContent = "No messages on this page.";
      section.appendChild(empty);
    }
    var pageno = document.querySelector(".pageno");
    if (pageno) {
      pageno.textContent = pageno.textContent.replace(/(\d+) total/, function (_, n) {
        var left = parseInt(n, 10) - 1;
        return (left > 0 ? left : 0) + " total";
      });
    }
  }

  var buttons = document.querySelectorAll("button.delete");
  for (var i = 0; i < buttons.length; i++) {
    buttons[i].addEventListener("click", function (ev) {
      ev.preventDefault();
      var button = ev.currentTarget;
      var token = tokenInput.value;
      if (!token) {
        setStatus("Enter the admin token first.");
        tokenInput.focus();
        return;
      }
      var id = button.value;
      button.disabled = true;
      setStatus("");
      fetch("/api/messages/" + encodeURIComponent(id), {
        method: "DELETE",
        headers: { "Authorization": "Bearer " + token },
        credentials: "same-origin"
      }).then(function (res) {
        if (res.status === 204) {
          removeArticle(id);
          setStatus("Deleted #" + id + ".");
          return;
        }
        if (res.status === 404) {
          removeArticle(id);
          setStatus("Message #" + id + " was already deleted.");
          return;
        }
        button.disabled = false;
        if (res.status === 401 || res.status === 403) {
          setStatus("Invalid admin token.");
          tokenInput.focus();
          return;
        }
        setStatus("Delete failed (" + res.status + ").");
      }).catch(function () {
        button.disabled = false;
        setStatus("Delete failed: network error.");
      });
    });
  }
})();
